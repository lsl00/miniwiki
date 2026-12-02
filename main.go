package main

import (
	"embed"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"strings"
	"time"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

func main() {
	addr := flag.String("addr", "127.0.0.1:8787", "监听地址，默认仅本机")
	data := flag.String("data", "./data", "Wiki 数据目录")
	auth := flag.String("auth", "", "HTTP Basic 认证，格式 user:password（对外监听时必填）")
	seed := flag.Bool("seed", true, "数据目录为空时写入示例首页")
	flag.Parse()

	if *auth != "" && !strings.Contains(*auth, ":") {
		log.Fatal("-auth 需要 user:password 格式")
	}
	if !isLoopbackAddr(*addr) && *auth == "" {
		log.Fatal("拒绝在非本机地址上无认证运行；请加 -auth user:password（并建议置于 TLS 反向代理之后）")
	}

	store, err := NewStore(*data)
	if err != nil {
		log.Fatalf("数据目录不可用: %v", err)
	}
	if *seed {
		seedWelcome(store)
	}
	srv, err := NewServer(store, *auth)
	if err != nil {
		log.Fatalf("初始化失败: %v", err)
	}

	hs := &http.Server{
		Addr:              *addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      90 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	log.Printf("MiniWiki: http://%s  (数据目录 %s)", *addr, store.Root)
	log.Printf("警告: 原始 HTML 已完全放开，页面内的脚本会在浏览器中执行；只打开可信内容")
	if *auth != "" && !isLoopbackAddr(*addr) {
		log.Printf("提示: 认证凭据经明文 HTTP 传输，请使用 TLS 反向代理")
	}
	if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("服务退出: %v", err)
	}
}

func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// seedWelcome 只在数据目录里没有任何 Markdown 时写入示例首页。
func seedWelcome(store *Store) {
	snap, err := store.Snapshot()
	if err != nil || len(snap.Pages) > 0 {
		return
	}
	if _, err := store.Write("index", []byte(welcomeMarkdown)); err != nil {
		log.Printf("写入示例首页失败: %v", err)
	}
}

const welcomeMarkdown = `# 欢迎使用 MiniWiki

这是你的第一篇笔记。所有内容都是数据目录中的普通 Markdown 文件，用任何编辑器都能打开。

## 开始写作

- 点击右上角 **＋** 新建页面，路径可以包含目录，例如 ` + "`notes/go-tips`" + `。
- 编辑时支持实时预览、粘贴图片、拖拽附件，` + "`Ctrl+S`" + ` 保存。
- 侧边栏目录由文件系统自动生成，新建的子目录会自动出现。

## 内部链接

用 [[Go 笔记]] 这样的 WikiLink 链接其他页面；如果页面还不存在，点击它会直接进入创建界面。

普通 Markdown 链接同样有效，例如 ` + "`[链接](notes/foo.md)`" + `；页面不存在时会显示为待创建链接。

## 小技巧

- 反向链接会自动显示在页面底部。
- 搜索同时匹配标题与正文。
- 删除页面前请确认，页面文件会从磁盘移除。
`
