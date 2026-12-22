package main

import (
	"embed"
	"encoding/base64"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"Terraria_helper/internal/kb"

	"Terraria_helper/internal/llm"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

// Wails 使用 Go 的 `embed` 包将前端文件嵌入到二进制文件中。
// frontend/dist 目录下的所有文件都会被嵌入二进制文件，
// 并提供给前端使用。
// 更多信息见 https://pkg.go.dev/embed。

//go:embed all:frontend/dist
var assets embed.FS

func init() {
	// 注册一个数据类型为 string 的自定义事件。
	// 这不是必须的，但绑定生成器会识别已注册的事件，
	// 并为它们生成强类型的 JS/TS API。
	application.RegisterEvent[string]("time")
}

// main 函数是应用程序入口：初始化应用、创建窗口，
// 并启动一个每秒发送一次时间事件的 goroutine。
// 随后运行应用，并记录可能出现的错误。
func main() {

	// 数据层双模式：
	//   - 默认（包括双击运行的发布版 exe）：用内嵌 SQLite（解压到 %APPDATA%，按版本自动升级）
	//   - 显式带 -mysql / --mysql 参数启动时：连 MySQL（本地开发调试用；抓取脚本与测试仍直接读 TERRARIA_DSN）
	// 注意：不能只凭环境变量 TERRARIA_DSN 切 MySQL，否则开发机上双击新 exe 会绕过内嵌新库，
	// 出现「exe 是最新的、数据却是旧 MySQL」的问题。
	useMySQL := false
	for _, arg := range os.Args[1:] {
		if arg == "-mysql" || arg == "--mysql" {
			useMySQL = true
			break
		}
	}
	var repo kb.Repository
	var updateDir string
	dsn := ""
	if useMySQL {
		dsn = os.Getenv("TERRARIA_DSN")
	}
	if dsn != "" {
		r, err := kb.NewMySQLRepository(dsn)
		if err != nil {
			log.Fatal("连接 MySQL 失败：", err)
		}
		repo = r
		log.Printf("数据层：MySQL（开发模式）")
	} else {
		dbPath, err := sqliteDBPath()
		if err != nil {
			log.Fatal("准备 SQLite 数据库失败：", err)
		}
		updateDir, err = appDataDir()
		if err != nil {
			log.Fatal("准备数据目录失败：", err)
		}
		r, err := kb.NewSQLiteRepository(dbPath)
		if err != nil {
			log.Fatal("打开 SQLite 失败：", err)
		}
		repo = r
		log.Printf("数据层：内嵌 SQLite（发布模式）：%s", dbPath)
	}
	defer repo.Close() // app.Run() 退出时自动释放

	// 模型配置：优先读设置面板保存的 config.json，环境变量作为开发期 fallback。
	// 发布版用户没有环境变量，首次启动 config.json 不存在 → 需在设置面板填 key。
	savedCfg, cfgErr := loadAPIConfig()
	if cfgErr != nil {
		log.Printf("读取模型配置失败：%v", cfgErr)
	}
	textKey := savedCfg.TextAPIKey
	if textKey == "" {
		textKey = os.Getenv("DEEPSEEK_API_KEY")
	}
	visionKey := savedCfg.VisionAPIKey
	if visionKey == "" {
		visionKey = os.Getenv("VISION_API_KEY")
	}
	textBase := savedCfg.TextBaseURL
	if textBase == "" {
		textBase = "https://api.deepseek.com"
	}
	textModel := savedCfg.TextModel
	if textModel == "" {
		textModel = "deepseek-v4-flash"
	}
	visionBase := savedCfg.VisionBaseURL
	if visionBase == "" {
		visionBase = "https://open.bigmodel.cn/api/paas/v4"
	}
	visionModel := savedCfg.VisionModel
	if visionModel == "" {
		visionModel = "glm-4.6v-flash"
	}

	var llmClient, visionClient *llm.Client
	if textKey != "" {
		llmClient = llm.New(llm.Config{BaseURL: textBase, APIKey: textKey, Model: textModel})
		log.Printf("文本模型已启用：%s (%s)", textModel, textBase)
	} else {
		log.Printf("文本模型未配置，请在设置 → 模型配置里填写 API Key")
	}
	if visionKey != "" {
		visionClient = llm.New(llm.Config{BaseURL: visionBase, APIKey: visionKey, Model: visionModel})
		log.Printf("视觉模型已启用：%s (%s)", visionModel, visionBase)
	} else {
		log.Printf("视觉模型未配置，识图功能不可用；文本问答不受影响")
	}

	assistant := NewAssistantService(repo, llmClient, visionClient)
	// 发布版启用自动更新检查（开发模式连 MySQL 时不需要）
	if updateDir != "" {
		assistant.updater = newUpdateController(updateDir, resolveUpdateURL())
	}

	// 通过必要的选项创建一个新的 Wails 应用。
	// 'Name' 和 'Description' 用于应用元数据。
	// 'Assets' 配置静态资源服务器，'FS' 指向前端文件。
	// 'Services' 是要暴露给前端的 Go 服务实例列表，前端可以调用这些实例的方法。
	// 'Mac' 选项用于定制 macOS 下的应用行为。
	app := application.New(application.Options{
		Name:        "Terraria_helper",
		Description: "A demo of using raw HTML & CSS",
		Services: []application.Service{
			application.NewService(&GreetService{}),
			application.NewService(assistant),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
	})

	// 创建窗口并设置必要选项。
	// 'Title' 是窗口标题。
	// 'Mac' 选项用于定制 macOS 下的窗口行为。
	// 'BackgroundColour' 是窗口背景色。
	// 'URL' 是 webview 中要加载的地址。
	win := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: "Terraria 小助手~",
		// 窗口尺寸按黄金比例设置（1000 / 618 ≈ 1.618）。
		Width:  1000,
		Height: 618,
		// 开启 Wails 原生文件拖放：Windows WebView2 拖文件进来时由这里拿路径并读成 base64 发给前端。
		EnableFileDrop: true,
		Mac: application.MacWindow{
			InvisibleTitleBarHeight: 50,
			Backdrop:                application.MacBackdropTranslucent,
			TitleBar:                application.MacTitleBarHiddenInset,
		},
		BackgroundColour: application.NewRGB(6, 7, 15),
		URL:              "/",
	})

	// 拖入图片：Wails 原生拖放事件只给文件路径，这里把图片读成 base64 再推给前端压缩预览。
	// 非图片/超大图/读取失败也回推 error，由前端用气泡提示。
	win.OnWindowEvent(events.Common.WindowFilesDropped, func(event *application.WindowEvent) {
		files := event.Context().DroppedFiles()
		if len(files) == 0 {
			return
		}
		data, mime, name, errMsg := loadDroppedImage(files[0])
		if errMsg != "" {
			app.Event.Emit("image:file-dropped", map[string]any{"name": name, "error": errMsg})
			return
		}
		app.Event.Emit("image:file-dropped", map[string]any{
			"name":   name,
			"mime":   mime,
			"base64": base64.StdEncoding.EncodeToString(data),
		})
	})

	// 把 Wails 事件发射器注入服务层，供流式输出逐块推送回答文字。
	// 服务层只依赖这个回调，不直接持有 app 实例，便于单测。
	assistant.setEmitter(func(name string, data any) {
		app.Event.Emit(name, data)
	})
	assistant.startUpdateChecker()

	// 创建一个 goroutine，每秒发送一次包含当前时间的事件。
	// 前端可以监听该事件并据此更新界面。
	go func() {
		for {
			now := time.Now().Format(time.RFC1123)
			app.Event.Emit("time", now)
			time.Sleep(time.Second)
		}
	}()

	// 运行应用，该调用会一直阻塞直到应用退出。
	appErr := app.Run()

	// 如果运行期间发生错误，记录并退出。
	if appErr != nil {
		log.Fatal(appErr)
	}
}

// droppedImageMime 按扩展名判断拖入文件是不是图片，返回 MIME；不认识返回空串。
func droppedImageMime(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".bmp":
		return "image/bmp"
	}
	return ""
}

// loadDroppedImage 读取第一次拖入的图片文件（上限 25MB），返回内容、MIME、文件名或给用户看的错误提示。
func loadDroppedImage(path string) (data []byte, mime, name, errMsg string) {
	name = filepath.Base(path)
	mime = droppedImageMime(path)
	if mime == "" {
		return nil, "", name, "只支持图片文件（png/jpg/gif/webp/bmp 等）。"
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return nil, "", name, "读取拖入的图片失败，请重试。"
	}
	const maxDroppedImageBytes = 25 << 20
	if info.Size() > maxDroppedImageBytes {
		return nil, "", name, "图片太大（超过 25MB），请压缩后再拖入。"
	}
	data, err = os.ReadFile(path)
	if err != nil {
		return nil, "", name, "读取拖入的图片失败，请重试。"
	}
	return data, mime, name, ""
}
