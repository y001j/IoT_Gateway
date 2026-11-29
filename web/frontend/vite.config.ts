import { defineConfig, loadEnv } from 'vite'
import react from '@vitejs/plugin-react'

// https://vitejs.dev/config/
export default defineConfig(({ mode }) => {
  // 加载环境变量
  const env = loadEnv(mode, process.cwd(), '')
  
  return {
  plugins: [react()],
  resolve: {
    alias: {
      '@': new URL('./src', import.meta.url).pathname,
    },
  },
  optimizeDeps: {
    include: ['react', 'react-dom', 'antd', 'echarts', 'monaco-editor'],
  },
  server: {
    port: 3000,
    host: true,
    proxy: {
      // WebSocket（必须在 '/api' 之前）。前端连接同源的 /api/v1/ws/realtime，由这里转发到网关。
      // 以前前端直连 ws://localhost:8081：连接前的 fetch 端点测试被浏览器的跨域限制拦截，
      // WebSocket 握手的 Origin（:3000）也通不过后端的同源校验，页面一直显示"连接已断开"
      '/api/v1/ws': {
        target: env.VITE_WEB_API_URL || env.WEB_API_URL || 'http://localhost:8081',
        ws: true,
        changeOrigin: true,
        secure: false,
        configure: (proxy) => {
          const target = env.VITE_WEB_API_URL || env.WEB_API_URL || 'http://localhost:8081';
          // changeOrigin 把 Host 改成了网关地址，Origin 也要一致才能通过后端的同源校验（仅本地开发服务器）
          proxy.on('proxyReqWs', (proxyReq) => {
            proxyReq.setHeader('origin', new URL(target).origin);
          });
          proxy.on('error', (err) => console.log('WebSocket代理错误:', err.message));
        },
      },
      '/api': {
        target: env.VITE_WEB_API_URL || env.WEB_API_URL || 'http://localhost:8081',  // Web API服务端口
        changeOrigin: true,
        secure: false,
        configure: (proxy) => {
          proxy.on('error', (err) => {
            console.log('API代理错误:', err);
            console.log('尝试连接到:', env.VITE_WEB_API_URL || env.WEB_API_URL || 'http://localhost:8081');
          });
          proxy.on('proxyReq', (proxyReq, req, _res) => {
            console.log('API代理请求:', req.method, req.url, '-> ' + (env.VITE_WEB_API_URL || env.WEB_API_URL || 'http://localhost:8081') + req.url);
          });
          proxy.on('proxyRes', (proxyRes, req, _res) => {
            console.log('API代理响应:', proxyRes.statusCode, req.url);
          });
        },
      },
      '/health': {
        target: 'http://localhost:8081',
        changeOrigin: true,
        secure: false,
      },
      '/metrics': {
        target: env.VITE_GATEWAY_URL || env.GATEWAY_URL || 'http://localhost:8080',  // 根据配置文件更新：网关主服务的端口
        changeOrigin: true,
        secure: false,
        configure: (proxy, _options) => {
          proxy.on('error', (err, _req, _res) => {
            console.log('Metrics代理错误:', err);
            console.log('尝试连接到:', env.VITE_GATEWAY_URL || env.GATEWAY_URL || 'http://localhost:8080');
          });
          proxy.on('proxyReq', (proxyReq, req, _res) => {
            console.log('Metrics代理请求:', req.method, req.url, '-> ' + (env.VITE_GATEWAY_URL || env.GATEWAY_URL || 'http://localhost:8080') + req.url);
          });
        },
      },
    },
  },
  build: {
    rollupOptions: {
      output: {
        manualChunks: {
          vendor: ['react', 'react-dom'],
          antd: ['antd'],
          charts: ['echarts'],
        },
      },
    },
    // 增加 chunk 大小警告限制
    chunkSizeWarningLimit: 1000,
  },
  css: {
    modules: {
      localsConvention: 'camelCase',
    },
    preprocessorOptions: {
      less: {
        javascriptEnabled: true,
      },
    },
  },
  }
})