package main

import (
	"Terraria_helper/internal/llm"
	"context"
	"fmt"
	"os"
)

func main() {
	key := os.Getenv("DEEPSEEK_API_KEY")
	if key == "" {
		fmt.Println("请先设置 DEEPSEEK_API_KEY")
		return
	}
	client := llm.New(llm.Config{
		BaseURL: "https://api.deepseek.com",
		APIKey:  key,
		Model:   "deepseek-v4-flash",
	})
	ans, err := client.Chat(context.Background(), []llm.Message{
		{Role: "user", Content: "用一句话介绍泰拉瑞亚"},
	})
	if err != nil {
		fmt.Println("出错啦：", err)
		return
	}
	fmt.Println("回复：", ans)
}
