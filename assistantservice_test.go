package main

import (
	"fmt"
	"os"
	"testing"

	"Terraria_helper/internal/kb"
	"Terraria_helper/internal/llm"
)

func TestAskToolCalling(t *testing.T) {
	dsn := os.Getenv("TERRARIA_DSN")
	key := os.Getenv("DEEPSEEK_API_KEY")
	if dsn == "" || key == "" {
		t.Skip("需要先设置 TERRARIA_DSN 和 DEEPSEEK_API_KEY")
	}

	repo, err := kb.NewMySQLRepository(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	svc := NewAssistantService(repo, llm.New(llm.Config{
		BaseURL: "https://api.deepseek.com",
		APIKey:  key,
		Model:   "deepseek-v4-flash",
	}))

	ans, err := svc.Ask("骷髅王打10次，至少掉一次骷髅头法书的概率是多少？")
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("回答:", ans.Text)
}

func TestToolStatusText(t *testing.T) {
	cases := []struct{ name, args, want string }{
		{"search_items", `{"keyword":"泰拉刃"}`, "正在翻物品图鉴「泰拉刃」"},
		{"search_guides", `{"keyword":"星神游龙"}`, "正在翻攻略资料「星神游龙」"},
		{"search_npcs", `{"keyword":"骷髅王"}`, "正在翻怪物图鉴「骷髅王」"},
		{"recipes_producing", `{"item_id":12}`, "正在查合成配方"},
		{"drops_from_npc", `{"npc_id":5}`, "正在查怪物掉落表"},
		{"unknown_tool", `{}`, "正在翻资料"},
	}
	for _, c := range cases {
		if got := toolStatusText(c.name, c.args); got != c.want {
			t.Errorf("toolStatusText(%q) = %q, want %q", c.name, got, c.want)
		}
	}
}
