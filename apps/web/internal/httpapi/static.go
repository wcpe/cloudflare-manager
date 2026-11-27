package httpapi

import (
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/cloudflare-manager/internal/webui"
)

// ginStatic 托管内嵌的前端产物。
// 未匹配的路径回退到 index.html，以支持前端路由。
func (s *Server) ginStatic() gin.HandlerFunc {
	dist, err := webui.FS()
	if err != nil {
		return func(c *gin.Context) {
			c.String(http.StatusServiceUnavailable, "前端资源未构建，请先执行 pnpm build:ui")
		}
	}

	return func(c *gin.Context) {
		if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
			c.AbortWithStatusJSON(http.StatusMethodNotAllowed, errorBodyOf("不支持的方法"))
			return
		}

		clean := strings.TrimPrefix(path.Clean(c.Request.URL.Path), "/")
		if clean == "" || clean == "." {
			clean = "index.html"
		}

		// 路径穿越防护：Clean 之后若仍含 .. 则拒绝
		if strings.Contains(clean, "..") {
			c.AbortWithStatusJSON(http.StatusBadRequest, errorBodyOf("非法路径"))
			return
		}

		if _, statErr := fs.Stat(dist, clean); statErr != nil {
			// 静态文件不存在时交给前端路由处理
			serveGinIndex(c, dist)
			return
		}

		if strings.HasPrefix(clean, "assets/") {
			// 带内容哈希的资源可长期缓存
			c.Header("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			c.Header("Cache-Control", "no-cache")
		}

		// 直接读文件输出，不用 http.FileServer：
		// 后者会把 /index.html 重定向到 /，多一次往返且对 API 客户端不友好。
		data, readErr := fs.ReadFile(dist, clean)
		if readErr != nil {
			serveGinIndex(c, dist)
			return
		}

		c.Header("Content-Type", contentTypeOf(clean))
		c.Data(http.StatusOK, contentTypeOf(clean), data)
	}
}

// contentTypeOf 按扩展名返回 Content-Type。
// 只覆盖前端产物实际会用到的类型，避免引入额外映射表。
func contentTypeOf(name string) string {
	switch {
	case strings.HasSuffix(name, ".html"):
		return "text/html; charset=utf-8"
	case strings.HasSuffix(name, ".js"), strings.HasSuffix(name, ".mjs"):
		return "text/javascript; charset=utf-8"
	case strings.HasSuffix(name, ".css"):
		return "text/css; charset=utf-8"
	case strings.HasSuffix(name, ".json"):
		return "application/json; charset=utf-8"
	case strings.HasSuffix(name, ".svg"):
		return "image/svg+xml"
	case strings.HasSuffix(name, ".png"):
		return "image/png"
	case strings.HasSuffix(name, ".jpg"), strings.HasSuffix(name, ".jpeg"):
		return "image/jpeg"
	case strings.HasSuffix(name, ".woff2"):
		return "font/woff2"
	case strings.HasSuffix(name, ".ico"):
		return "image/x-icon"
	default:
		return "application/octet-stream"
	}
}

// serveGinIndex 输出 index.html，用于 SPA 路由回退。
func serveGinIndex(c *gin.Context, dist fs.FS) {
	data, err := fs.ReadFile(dist, "index.html")
	if err != nil {
		c.String(http.StatusServiceUnavailable, "前端资源缺失：找不到 index.html")
		return
	}
	c.Header("Cache-Control", "no-cache")
	c.Data(http.StatusOK, "text/html; charset=utf-8", data)
}

// errorBodyOf 构造统一格式的错误响应体。
func errorBodyOf(message string) errorBody {
	var body errorBody
	body.Error.Message = message
	return body
}
