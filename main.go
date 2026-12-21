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

	//从环境变量读取库连接串，密码不写进代码
	dsn := os.Getenv("TERRARIA_DSN")
	if dsn == "" {
		log.Fatal("环境变量 TERRARIA_DSN 未设置，无法连接数据库")
	}

	//按顺序创建：repo → service
	repo, err := kb.NewMySQLRepository(dsn)
	if err != nil {
		log.Fatal("连接数据库失败：", err)
	}
	defer repo.Close() // app.Run() 退出时自动释放

	// 文本模型：沿用能跑通的那组值
	llmClient := llm.New(llm.Config{
		BaseURL: "https://api.deepseek.com",
		APIKey:  os.Getenv("DEEPSEEK_API_KEY"),
		Model:   "deepseek-v4-flash", // 用你刚才跑通的模型名
	})

	// 视觉模型：识图用。默认智谱 GLM-4.6V-Flash（长期免费、国内直连、OpenAI 兼容）。
	// 全走环境变量，想换厂商改这三个值即可，无需改代码。VISION_API_KEY 为空则识图功能不可用。
	visionBaseURL := os.Getenv("VISION_BASE_URL")
	if visionBaseURL == "" {
		visionBaseURL = "https://open.bigmodel.cn/api/paas/v4"
	}
	visionModel := os.Getenv("VISION_MODEL")
	if visionModel == "" {
		visionModel = "glm-4.6v-flash"
	}
	var visionClient *llm.Client
	if os.Getenv("VISION_API_KEY") != "" {
		visionClient = llm.New(llm.Config{
			BaseURL: visionBaseURL,
			APIKey:  os.Getenv("VISION_API_KEY"),
			Model:   visionModel,
		})
		log.Printf("视觉模型已启用：%s (%s)", visionModel, visionBaseURL)
	} else {
		log.Printf("视觉模型未配置（VISION_API_KEY 为空），识图功能不可用；文本问答不受影响")
	}

	assistant := NewAssistantService(repo, llmClient, visionClient)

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
	err = app.Run()

	// 如果运行期间发生错误，记录并退出。
	if err != nil {
		log.Fatal(err)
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
