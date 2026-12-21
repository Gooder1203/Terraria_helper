package main

import (
	"os"
	"path/filepath"
)

// 聊天记录持久化：把前端展示用的 Conversation[] 以 JSON 字符串存到磁盘。
// 后端只当"文件搬运工"，不解析内容——序列化/反序列化全交给前端，
// 这样后端不用定义和前端 ChatMsg 联合类型一一对应的 Go 结构体。
//
// 注意：这里存的是"给用户看的聊天记录"，和 AssistantService.history（喂 LLM 的最近 N 轮）
// 是两码事。后者仍随程序退出清空、由「新对话」按钮的 ClearHistory() 管理。

// historyFilePath 返回 %APPDATA%/Terraria_helper/history.json。
// os.UserConfigDir() 在 Windows 上是 %APPDATA%，macOS 是 ~/Library/Application Support，
// Linux 是 ~/.config，跨平台且不用硬编码用户名。
func historyFilePath() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "Terraria_helper")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return filepath.Join(dir, "history.json"), nil
}

// LoadHistory 读取聊天记录 JSON 字符串。
// 文件不存在返回空串（前端当成"无历史"处理，不算错误）。
func (a *AssistantService) LoadHistory() (string, error) {
	p, err := historyFilePath()
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return "", nil
	}
	return string(data), err
}

// SaveHistory 原子写入聊天记录 JSON 字符串。
// 先写 .tmp 再 Rename，避免写到一半崩溃/断电留下半截 JSON 导致下次全丢。
func (a *AssistantService) SaveHistory(payload string) error {
	p, err := historyFilePath()
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, []byte(payload), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}
