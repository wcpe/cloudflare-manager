// MCP 的 stdio 传输层。
//
// 与 HTTP 传输（见 httpapi/mcp_endpoint.go）的区别只是「消息从哪来、往哪去」：
// 这里从 stdin 逐行读 JSON-RPC，向 stdout 逐行写响应，服务端逻辑完全复用
// Server.Handle，不存在两套实现。
//
// stdio 适合「编辑器/桌面客户端把本二进制当子进程拉起」的场景：
// 不需要开端口、不需要登录、天然只限本机。
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// stdioMaxLineBytes 是单行 JSON-RPC 消息的字节上限。
//
// MCP stdio 传输规定「一行一条消息」，因此单行长度天然有界。
// 但工具参数里可能塞进很大的请求体（例如 cf_request 的 body），
// 所以上限不能取太小；给 4MB 既够用，也能挡住把内存吃光的畸形输入。
const stdioMaxLineBytes = 4 << 20

// errLineTooLong 表示某一行超过了 stdioMaxLineBytes。
var errLineTooLong = errors.New("单行消息超过 4MB 上限")

// ServeStdio 以 MCP stdio 传输运行服务，直到输入结束或 ctx 取消。
//
// 约定（必须严格遵守，否则会污染协议流）：
//   - stdin 每行一条 JSON-RPC 消息；
//   - stdout 每行一条响应，除此之外不写任何东西——日志一律走 stderr，
//     main 在进入本模式前已把 slog 的默认输出锁定到 stderr；
//   - 通知类消息（Handle 返回 nil）不产生输出。
//
// 返回 nil 表示输入干净结束（EOF）；返回错误表示读写出错或 ctx 被取消。
//
// 关于「可中断」：stdin 是不可关闭的（os.Stdin 无法 Close 成可读状态），
// 因此单纯在循环顶部检查 ctx 是不够的——若此刻正阻塞在 ReadSlice 上，
// 取消 ctx 也不会让它返回。这里把读取放到独立 goroutine，
// 主循环用 select 同时等「读到的行」和 ctx.Done()，这样取消能立即生效。
//
// 代价是取消后读 goroutine 仍会阻塞在 Read 上，直到管道被另一端关闭。
// 这是可接受的：生产路径里 ctx 取消等同于进程即将退出，泄漏的 goroutine
// 随进程一起消失；测试里调用方应关闭输入侧的写入端，让它自然退出。
func ServeStdio(ctx context.Context, s *Server, in io.Reader, out io.Writer) error {
	reader := bufio.NewReaderSize(in, 64*1024)
	writer := bufio.NewWriter(out)

	// 读结果通道。带 1 个缓冲：即使主循环已因 ctx 取消退出，
	// 读 goroutine 也能把结果放进去而不永久阻塞（随后随进程/管道关闭回收）。
	lines := make(chan stdioRead, 1)

	go func() {
		defer close(lines)
		for {
			line, err := readStdioLine(reader)
			// 先检查 ctx：取消后不再投递，让 goroutine 尽快退出
			select {
			case <-ctx.Done():
				return
			case lines <- stdioRead{line: line, err: err}:
			}
			// 只有「读取真的结束了」才退出循环。
			// 注意 errLineTooLong 不是终止条件：那只是当前这一行超长，
			// 后续行仍然可以正常解析（readStdioLine 已把该行丢弃到行尾）。
			if err != nil && !errors.Is(err, errLineTooLong) {
				return
			}
		}
	}()

	for {
		var msg stdioRead
		var ok bool
		select {
		case <-ctx.Done():
			return ctx.Err()
		case msg, ok = <-lines:
			if !ok {
				// 读 goroutine 已退出且没有更多结果
				return nil
			}
		}

		line, readErr := msg.line, msg.err

		switch {
		case errors.Is(readErr, errLineTooLong):
			// 已把超长行整行丢弃，回一条解析错误后继续读下一行。
			// 按 JSON-RPC 规范，解析失败不终止会话。
			if err := writeStdioResponse(writer, &jsonrpcResponse{
				JSONRPC: "2.0",
				Error:   &rpcError{Code: codeParseError, Message: errLineTooLong.Error()},
			}); err != nil {
				return err
			}
			continue
		case readErr != nil && !errors.Is(readErr, io.EOF):
			return fmt.Errorf("读取 stdin 失败：%w", readErr)
		}

		// 空行（含只有空白字符的行）直接跳过，不算消息。
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			continue
		}

		if resp := s.Handle(ctx, trimmed); resp != nil {
			if err := writeStdioResponse(writer, resp); err != nil {
				return err
			}
		}

		// 最后一行没有换行符时 readErr 也会是 EOF：处理完这条再退出。
		if errors.Is(readErr, io.EOF) {
			return nil
		}
	}
}

// stdioRead 是一次读取的结果，在读 goroutine 与主循环之间传递。
type stdioRead struct {
	line []byte
	err  error
}

// readStdioLine 读取一行并去掉行尾的 \r\n / \n。
//
// 用 bufio.Reader 而不是 bufio.Scanner：Scanner 的 token 超限会在
// 64KB 默认缓冲处直接终止整个扫描，而我们希望「超长行」只影响那一行。
// 超长时会把剩余部分一直丢到行尾，保证后续行仍能被正确切分。
func readStdioLine(r *bufio.Reader) ([]byte, error) {
	var buf []byte
	tooLong := false

	for {
		chunk, err := r.ReadSlice('\n')
		if !tooLong {
			if len(buf)+len(chunk) > stdioMaxLineBytes {
				tooLong = true
				buf = nil
			} else {
				buf = append(buf, chunk...)
			}
		}

		if err == nil {
			// 读到 '\n'，一行结束
			if tooLong {
				return nil, errLineTooLong
			}
			return trimLineEnding(buf), nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			if tooLong {
				return nil, errLineTooLong
			}
			return trimLineEnding(buf), io.EOF
		}
		return nil, err
	}
}

// trimLineEnding 去掉行尾的 \n 与 \r。
func trimLineEnding(b []byte) []byte {
	b = bytes.TrimSuffix(b, []byte("\n"))
	return bytes.TrimSuffix(b, []byte("\r"))
}

// writeStdioResponse 把一条响应序列化成单行 JSON 并立刻刷新。
//
// 必须逐条 flush：客户端在等这条响应才会发下一条，
// 攒在缓冲区里会造成握手超时。
func writeStdioResponse(w *bufio.Writer, resp *jsonrpcResponse) error {
	payload, err := json.Marshal(resp)
	if err != nil {
		// 响应本身序列化失败属于内部错误，不能让客户端永远等下去，
		// 退化成一条固定格式的内部错误响应。
		payload = []byte(`{"jsonrpc":"2.0","error":{"code":-32603,"message":"响应序列化失败"}}`)
	}
	if _, err := w.Write(payload); err != nil {
		return fmt.Errorf("写入 stdout 失败：%w", err)
	}
	if err := w.WriteByte('\n'); err != nil {
		return fmt.Errorf("写入 stdout 失败：%w", err)
	}
	if err := w.Flush(); err != nil {
		return fmt.Errorf("刷新 stdout 失败：%w", err)
	}
	return nil
}
