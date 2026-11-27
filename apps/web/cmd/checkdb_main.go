package main

import (
	"fmt"
	"os"

	"github.com/wcpe/cloudflare-manager/internal/accounts"
)

func main() {
	s, err := accounts.Open(os.Args[1])
	if err != nil {
		fmt.Println("打开失败:", err)
		os.Exit(1)
	}
	defer s.Close()
	list, _ := s.Load()
	fmt.Printf("数据库中共 %d 个账户:\n", len(list))
	for _, a := range list {
		fmt.Printf("  #%d %s | %s | note=%q\n", a.ID, a.Name, accounts.MaskToken(a.Token), a.Note)
	}
}
