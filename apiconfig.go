package main

import (
	"log"

	"Terraria_helper/internal/llm"
)

// APISettingsDTO 前端设置面板展示用的配置（不含 key 明文，只告诉前端"是否已配置"）。
type APISettingsDTO struct {
	TextConfigured  bool
	VisionConfigured bool
	TextBaseURL     string
	TextModel       string
	VisionBaseURL   string
	VisionModel     string
}

// GetAPISettings 返回当前模型配置状态（不暴露 key）。
func (a *AssistantService) GetAPISettings() APISettingsDTO {
	a.mu.Lock()
	defer a.mu.Unlock()
	d := APISettingsDTO{
		TextConfigured: a.llmClient != nil,
		VisionConfigured: a.visionClient != nil,
	}
	if a.llmClient != nil {
		d.TextBaseURL = a.llmClient.Endpoint()
		d.TextModel = a.llmClient.ModelName()
	}
	if a.visionClient != nil {
		d.VisionBaseURL = a.visionClient.Endpoint()
		d.VisionModel = a.visionClient.ModelName()
	}
	return d
}

// SetAPISettings 运行时更新模型配置：重建 client 并持久化到 config.json。
// 传空 key 表示保留原 key（前端输入框留空时不覆盖）；传空 URL/Model 用默认值。
func (a *AssistantService) SetAPISettings(cfg APIConfig) string {
	a.mu.Lock()
	defer a.mu.Unlock()

	// 读取已保存配置，用于"空 key 保留原值"
	saved, err := loadAPIConfig()
	if err != nil {
		log.Printf("读取模型配置失败：%v", err)
	}
	if cfg.TextAPIKey == "" {
		cfg.TextAPIKey = saved.TextAPIKey
	}
	if cfg.VisionAPIKey == "" {
		cfg.VisionAPIKey = saved.VisionAPIKey
	}
	if cfg.TextBaseURL == "" {
		cfg.TextBaseURL = "https://api.deepseek.com"
	}
	if cfg.TextModel == "" {
		cfg.TextModel = "deepseek-v4-flash"
	}
	if cfg.VisionBaseURL == "" {
		cfg.VisionBaseURL = "https://open.bigmodel.cn/api/paas/v4"
	}
	if cfg.VisionModel == "" {
		cfg.VisionModel = "glm-4.6v-flash"
	}
	if cfg.UpdateURL == "" {
		cfg.UpdateURL = saved.UpdateURL // 保存模型配置时不清空更新源
	}

	// 重建文本 client
	if cfg.TextAPIKey != "" {
		a.llmClient = llm.New(llm.Config{BaseURL: cfg.TextBaseURL, APIKey: cfg.TextAPIKey, Model: cfg.TextModel})
	} else {
		a.llmClient = nil
	}
	// 重建视觉 client
	if cfg.VisionAPIKey != "" {
		a.visionClient = llm.New(llm.Config{BaseURL: cfg.VisionBaseURL, APIKey: cfg.VisionAPIKey, Model: cfg.VisionModel})
	} else {
		a.visionClient = nil
	}

	if err := saveAPIConfig(cfg); err != nil {
		log.Printf("保存模型配置失败：%v", err)
		return "已应用，但保存到本地失败（重启后需重新填写）"
	}
	return "配置已保存"
}
