// NewAPI-Sync-Hub 服务端主程序入口。
// 负责加载环境变量、初始化 SQLite WAL 存储与 AES-256-GCM 密钥盒、恢复动态 Cron 定时调度器并启动 HTTP/SPA 服务。
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	newapisynchub "newapi-sync-hub"
	"newapi-sync-hub/internal/api"
	"newapi-sync-hub/internal/crypto"
	"newapi-sync-hub/internal/engine"
	"newapi-sync-hub/internal/model"
	"newapi-sync-hub/internal/newapi"
	"newapi-sync-hub/internal/scheduler"
	"newapi-sync-hub/internal/sse"
)

func main() {
	port := getEnv("PORT", "3010")
	dataDir := getEnv("DATA_DIR", "./data")
	adminUser := getEnv("ADMIN_USERNAME", "admin")
	adminPass := getEnv("ADMIN_PASSWORD", "admin123456")
	masterKey := getEnv("MASTER_KEY", "newapi-sync-hub-default-master-key")

	box := crypto.NewBox(masterKey)
	db, err := model.InitDB(dataDir, box)
	if err != nil {
		log.Fatalf("[FATAL] 初始化 SQLite 数据库失败: %v", err)
	}

	broker := sse.NewBroker(250)
	reconciler := engine.NewReconciler(db, box, broker)
	sched := scheduler.NewManager(reconciler, broker)

	// 从数据库加载持久化的定时调度配置（默认开启，每 1 小时执行一次 "0 * * * *"）
	var settings model.SystemSettings
	if err := db.First(&settings, 1).Error; err == nil {
		if err := sched.Apply(settings.SchedulerEnabled, settings.CronExpr); err != nil {
			log.Printf("[WARN] 恢复定时表达式 [%s] 失败，回退至默认每 1 小时: %v", settings.CronExpr, err)
			_ = sched.Apply(settings.SchedulerEnabled, "0 * * * *")
		}
	}

	_, router := api.NewServer(api.ServerConfig{
		AdminUser:  adminUser,
		AdminPass:  adminPass,
		DB:         db,
		Box:        box,
		Broker:     broker,
		Reconciler: reconciler,
		Scheduler:  sched,
		FrontendFS: newapisynchub.FrontendFS,
	})

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("[INFO] NewAPI-Sync-Hub 已启动，监听端口 :%s (数据目录: %s)", port, dataDir)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("[FATAL] HTTP 服务异常退出: %v", err)
		}
	}()

	// 监听系统退出信号，优雅停机
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Println("[INFO] 正在停止定时调度器、注销缓存会话并关闭 HTTP 服务...")
	sched.Stop()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	newapi.LogoutAllCachedSessions(ctx)
	_ = srv.Shutdown(ctx)
}

// getEnv 读取环境变量，若未设置或为空则返回 fallback 默认值。
func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
