package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// APIConfig 用户在设置面板填的模型配置（发布版必需：朋友拿到 exe 没有环境变量）。
// 注意：key 明文存在 %APPDATA%/Terraria_helper/config.json，仅本机可读，
// 不适合多用户共享机器；练手项目可接受，正式产品应改用系统凭据管理器。
type APIConfig struct {
	TextAPIKey    string `json:"text_api_key"`
	TextBaseURL   string `json:"text_base_url"`
	TextModel     string `json:"text_model"`
	VisionAPIKey  string `json:"vision_api_key"`
	VisionBaseURL string `json:"vision_base_url"`
	VisionModel   string `json:"vision_model"`
	UpdateURL     string `json:"update_url,omitempty"` // 可选：自定义更新清单地址
}

func configPath() (string, error) {
	dir, err := appDataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.json"), nil
}

// loadAPIConfig 读取已保存的配置；文件不存在返回零值（不报错，首次运行正常）。
func loadAPIConfig() (APIConfig, error) {
	var cfg APIConfig
	p, err := configPath()
	if err != nil {
		return cfg, err
	}
	data, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// saveAPIConfig 原子写配置（.tmp + rename），避免中途崩溃留下半截文件。
func saveAPIConfig(cfg APIConfig) error {
	p, err := configPath()
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}
