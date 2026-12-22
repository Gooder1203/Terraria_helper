import { defineConfig } from "vite";
import wails from "@wailsio/runtime/plugins/vite";

// Vite 配置参考：https://vitejs.dev/config/
export default defineConfig({
  server: {
    host: "127.0.0.1",
    port: Number(process.env.WAILS_VITE_PORT) || 9245,
    strictPort: true,
  },
  plugins: [wails("./bindings")],
  // 不自动清空 dist：避免上万张小图触发系统安全删除代理逐个移入回收站而超时；
  // 每次构建直接覆盖 index.html 与资源，旧产物不影响运行。
  build: {
    emptyOutDir: false,
  },
});
