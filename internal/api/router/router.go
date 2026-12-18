package router

import (
	"cboard-go/internal/api/handlers"
	"cboard-go/internal/core/config"
	"cboard-go/internal/middleware"
	"cboard-go/internal/utils"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
)

func SetupRouter() *gin.Engine {
	r := gin.New()

	// 信任代理列表与 utils.GetRealClientIP 使用同一份配置，避免出现两条互不感知的信任链：
	// 此前这里是硬编码 ["127.0.0.1","::1"]，而 GetRealClientIP 读 TRUSTED_PROXIES(.env)，
	// 两者不一致时空 ClientIP() 与 GetRealClientIP 会给出不同 IP
	// （同一请求在 server.log 与 audit_logs 里 IP 不同即由此而来）。
	//
	// 注意：Gin v1.11 中 SetTrustedProxies(nil) 表示不信任任何代理。
	// 传入无效值会返回错误，此时保持不信任（安全默认），并记录告警。
	if err := r.SetTrustedProxies(trustedProxiesForGin()); err != nil {
		utils.LogErrorMsg("failed to set trusted proxies: %v", err)
	}

	// 压缩中间件：Brotli 优先，不支持 br 的客户端 fallback 到 Gzip
	r.Use(middleware.CompressionMiddleware())

	r.Use(middleware.CORSMiddleware())
	r.Use(middleware.SecurityHeadersMiddleware())
	r.Use(middleware.ErrorRecoveryMiddleware())
	r.Use(middleware.LoggerMiddleware())
	r.Use(middleware.RequestIDMiddleware())
	// Prometheus 指标采集（QPS/延迟/并发），放在最外层记录完整耗时
	r.Use(middleware.MetricsMiddleware())

	// /metrics 端点：Prometheus 抓取（仅供内网监控，注意不要暴露公网）
	r.GET("/metrics", middleware.MetricsHandler())

	serveImmutableAsset := func(c *gin.Context) {
		c.Header("Cache-Control", "public, max-age=31536000, immutable")
		c.File("./frontend/dist/assets" + c.Param("filepath"))
	}
	r.GET("/assets/*filepath", serveImmutableAsset)
	r.GET("/static/*filepath", serveImmutableAsset)
	r.StaticFile("/favicon.ico", "./frontend/dist/favicon.ico")
	r.StaticFile("/vite.svg", "./frontend/dist/vite.svg")
	// 上传文件静态访问：只放行工单附件与站点图片等公开资源。
	// 不能对 ./uploads 整目录 r.Static —— 该目录下还有数据库备份（backups/*.db）、
	// 内核临时配置（config/）与仓库同步文件（repo_sync/），整目录暴露等于把
	// 全站数据库备份挂到公网可下载地址。
	r.GET("/uploads/*filepath", serveUploadFile)

	// GitHub 仓库同步的节点文件公开访问（维护模式下仍可用）
	r.GET("/repo-sync/*filepath", handlers.ServeRepoSyncFile)
	// 规则集（Clash rule-providers 引用）：广告拦截等大列表按天拉取，不内联进订阅
	r.GET("/rules/*filepath", handlers.ServeRuleSet)

	r.GET("/health", func(c *gin.Context) {
		utils.SuccessResponse(c, http.StatusOK, "", gin.H{
			"status":  "healthy",
			"version": "1.0.0",
		})
	})

	r.Use(middleware.MaintenanceMiddleware())

	api := r.Group("/api/v1")
	{
		auth := api.Group("/auth")
		{
			auth.POST("/register", middleware.RegisterRateLimitMiddleware(), handlers.Register)
			auth.POST("/login", middleware.LoginRateLimitMiddleware(), handlers.Login)
			auth.POST("/login-json", middleware.LoginRateLimitMiddleware(), handlers.LoginJSON)
			auth.POST("/refresh", handlers.RefreshToken)
			auth.POST("/logout", middleware.AuthMiddleware(), handlers.Logout)
			auth.POST("/verification/send", middleware.VerifyCodeRateLimitMiddleware(), handlers.SendVerificationCode)
			auth.POST("/verification/verify", middleware.ResetCodeRateLimitMiddleware(), handlers.VerifyCode)
			auth.POST("/forgot-password", middleware.VerifyCodeRateLimitMiddleware(), handlers.ForgotPassword)
			auth.POST("/reset-password", middleware.ResetCodeRateLimitMiddleware(), handlers.ResetPasswordByCode)
		}

		// 支付回调路由（在CSRF中间件之前，添加专门的日志中间件）
		api.POST("/payment/notify/:type", func(c *gin.Context) {
			utils.LogInfo("========== 收到支付回调请求 ==========")
			utils.LogInfo("路由中间件: method=%s, path=%s, type=%s, remote_addr=%s",
				c.Request.Method, c.Request.URL.Path, c.Param("type"), utils.GetRealClientIP(c))
			handlers.PaymentNotify(c)
		})
		api.GET("/payment/notify/:type", func(c *gin.Context) {
			utils.LogInfo("========== 收到支付回调请求(GET) ==========")
			utils.LogInfo("路由中间件: method=%s, path=%s, type=%s, remote_addr=%s",
				c.Request.Method, c.Request.URL.Path, c.Param("type"), utils.GetRealClientIP(c))
			handlers.PaymentNotify(c)
		})

		// 自建节点 agent 端点（无鉴权，凭 install_id+token，须在 CSRF 中间件之前）
		api.GET("/agent/install.sh", handlers.AgentInstallScript)
		api.POST("/agent/report", handlers.AgentReport)
		api.POST("/agent/report-batch", handlers.AgentReportBatch)
		api.POST("/agent/heartbeat", handlers.AgentHeartbeat)

		api.Use(middleware.CSRFMiddleware())

		users := api.Group("/users")
		users.Use(middleware.AuthMiddleware())
		{
			users.GET("/me", handlers.GetCurrentUser)
			users.PUT("/me", handlers.UpdateCurrentUser)
			users.GET("/dashboard-info", handlers.GetUserDashboard)
			users.POST("/change-password", handlers.ChangePassword)
			users.PUT("/preferences", handlers.UpdatePreferences)
			users.GET("/notification-settings", handlers.GetNotificationSettings)
			users.PUT("/notification-settings", handlers.UpdateUserNotificationSettings)
			users.GET("/privacy-settings", handlers.GetPrivacySettings)
			users.PUT("/privacy-settings", handlers.UpdatePrivacySettings)
			users.GET("/my-level", handlers.GetUserLevel)
			users.GET("/theme", handlers.GetUserTheme)
			users.PUT("/theme", handlers.UpdateUserTheme)
			users.GET("/login-history", handlers.GetLoginHistory)
			users.GET("/activities", handlers.GetUserActivities)
			users.GET("/subscription-resets", handlers.GetSubscriptionResets)
			users.GET("/devices", handlers.GetUserDevices)
			users.POST("/checkin", handlers.Checkin)
			users.GET("/checkin/status", handlers.GetCheckinStatus)
			users.GET("/checkin/history", handlers.GetMyCheckinHistory)
		}

		xboardCompat := api.Group("")
		xboardCompat.Use(middleware.AuthMiddleware())
		{
			xboardCompat.GET("/user/info", handlers.GetCurrentUserXBoardCompat)

			xboardCompat.GET("/user/subscribe", handlers.GetUserSubscriptionXBoardCompat)
		}

		subscriptions := api.Group("/subscriptions")
		subscriptions.Use(middleware.AuthMiddleware())
		{
			subscriptions.GET("", handlers.GetSubscriptions)
			subscriptions.GET("/:id", handlers.GetSubscription)
			subscriptions.POST("", handlers.CreateSubscription)
			subscriptions.GET("/user-subscription", handlers.GetUserSubscription)
			subscriptions.GET("/devices", handlers.GetUserSubscriptionDevices)
			subscriptions.POST("/reset-subscription", handlers.ResetUserSubscriptionSelf)
			subscriptions.POST("/send-subscription-email", handlers.SendSubscriptionEmailSelf)
			subscriptions.POST("/convert-to-balance", handlers.ConvertSubscriptionToBalance)
			subscriptions.POST("/devices/rebind", handlers.RebindCurrentDevice)
			subscriptions.DELETE("/devices/:id", handlers.DeleteDevice)
			subscriptions.PUT("/devices/:id/remark", handlers.UpdateDeviceRemark)
		}

		subscribePublic := api.Group("")
		subscribePublic.Use(middleware.CSRFExemptMiddleware())
		{
			subscribePublic.GET("/subscribe/:url", handlers.GetSubscriptionConfig)
			subscribePublic.GET("/subscriptions/clash/:url", handlers.GetSubscriptionConfig)
			subscribePublic.GET("/subscriptions/universal/:url", handlers.GetUniversalSubscription)

			subscribePublic.GET("/client/subscribe", handlers.GetClientSubscribeXBoardCompat)
		}

		services := api.Group("/services")
		services.Use(middleware.AuthMiddleware())
		{
			services.GET("/catalog", handlers.GetServiceCatalog)
			services.GET("/services", handlers.GetServiceServices)
			services.GET("/countries", handlers.GetServiceCountries)
			services.GET("/rent/services", handlers.GetServiceRentServices)
			services.GET("/rent/countries", handlers.GetServiceRentCountries)
			services.POST("/rent/orders", handlers.CreateServiceRentOrder)
			services.POST("/orders", handlers.CreateServiceOrder)
			services.GET("/orders", handlers.GetMyServiceOrders)
			services.GET("/orders/:orderNo", handlers.GetServiceOrderDetail)
			services.POST("/orders/:orderNo/finish", handlers.FinishServiceOrder)
			services.POST("/orders/:orderNo/cancel", handlers.CancelServiceOrder)
			services.GET("/orders/:orderNo/prolong-options", handlers.GetServiceProlongOptions)
			services.POST("/orders/:orderNo/prolong", handlers.ProlongServiceOrder)
		}
		orders := api.Group("/orders")
		orders.Use(middleware.AuthMiddleware())
		{
			orders.GET("", handlers.GetOrders)
			orders.POST("", handlers.CreateOrder)
			orders.POST("/custom", handlers.CreateCustomOrder)
			orders.POST("/upgrade-devices", handlers.UpgradeDevices)
			orders.GET("/stats", handlers.GetOrderStats)
			orders.POST("/:orderNo/pay", handlers.PayOrder)
			orders.POST("/:orderNo/cancel", handlers.CancelOrderByNo)
			orders.GET("/:orderNo/status", handlers.GetOrderStatusByNo)
			orders.GET("/id/:id", handlers.GetOrder)
		}

		packages := api.Group("/packages")
		{
			packages.GET("", handlers.GetPackages)
			packages.GET("/:id", handlers.GetPackage)
		}

		payment := api.Group("/payment")
		payment.Use(middleware.AuthMiddleware())
		{
			payment.GET("/methods", handlers.GetPaymentMethods)
			payment.POST("", handlers.CreatePayment)
			payment.GET("/status/:id", handlers.GetPaymentStatus)
		}
		api.GET("/payment-methods/active", handlers.GetPaymentMethods)

		// GeoIP 查询接口
		geoip := api.Group("/geoip")
		{
			geoip.GET("/lookup", handlers.LookupIPLocation)
			geoip.POST("/batch-lookup", handlers.BatchLookupIPLocation)
		}

		nodes := api.Group("/nodes")
		{
			nodes.GET("", middleware.TryAuthMiddleware(), handlers.GetNodes)
			nodes.GET("/stats", middleware.TryAuthMiddleware(), handlers.GetNodeStats)
			nodes.GET("/:id", middleware.AuthMiddleware(), handlers.GetNode)
		}
		nodesAuth := api.Group("/nodes")
		nodesAuth.Use(middleware.AuthMiddleware())
		nodesAuth.Use(middleware.AdminMiddleware())
		{
			nodesAuth.POST("/:id/test", handlers.TestNode)
			nodesAuth.POST("/batch-test", handlers.BatchTestNodes)
			nodesAuth.POST("/import-from-clash", handlers.ImportFromClash)
		}

		coupons := api.Group("/coupons")
		coupons.Use(middleware.AuthMiddleware())
		{
			coupons.GET("", handlers.GetCoupons)
			coupons.GET("/:code", handlers.GetCoupon)
			// 兼容旧前端路径
			coupons.POST("/verify", middleware.TryAuthMiddleware(), handlers.VerifyCoupon)
			coupons.POST("/validate", middleware.TryAuthMiddleware(), handlers.VerifyCoupon)
		}
		couponsAuth := coupons.Group("")
		couponsAuth.Use(middleware.AuthMiddleware())
		{
			couponsAuth.GET("/my", handlers.GetUserCoupons)
		}
		couponsAdmin := coupons.Group("/admin")
		couponsAdmin.Use(middleware.AuthMiddleware())
		couponsAdmin.Use(middleware.AdminMiddleware())
		{
			couponsAdmin.GET("", handlers.GetAdminCoupons)
			couponsAdmin.GET("/:id", handlers.GetAdminCoupon)
			couponsAdmin.POST("", handlers.CreateCoupon)
			couponsAdmin.PUT("/:id", handlers.UpdateCoupon)
			couponsAdmin.DELETE("/:id", handlers.DeleteCoupon)
		}

		notifications := api.Group("/notifications")
		notifications.Use(middleware.AuthMiddleware())
		{
			notifications.GET("", handlers.GetNotifications)
			notifications.GET("/unread-count", handlers.GetUnreadCount)
			notifications.PUT("/:id/read", handlers.MarkAsRead)
			notifications.PUT("/read-all", handlers.MarkAllAsRead)
			notifications.DELETE("/:id", handlers.DeleteNotification)
			notifications.GET("/user-notifications", handlers.GetUserNotifications)
		}
		notificationsAdmin := api.Group("/notifications/admin")
		notificationsAdmin.Use(middleware.AuthMiddleware())
		notificationsAdmin.Use(middleware.AdminMiddleware())
		{
			notificationsAdmin.GET("/notifications", handlers.GetAdminNotifications)
			notificationsAdmin.POST("/notifications", handlers.CreateAdminNotification)
			notificationsAdmin.PUT("/notifications/:id", handlers.UpdateAdminNotification)
			notificationsAdmin.DELETE("/notifications/:id", handlers.DeleteAdminNotification)
		}

		tickets := api.Group("/tickets")
		tickets.Use(middleware.AuthMiddleware())
		{
			tickets.GET("", handlers.GetTickets)
			tickets.GET("/unread-count", handlers.GetUnreadTicketRepliesCount)
			// 附件上传（用户端 + 管理端工单回复共用）
			tickets.POST("/upload", handlers.UploadTicketAttachment)
			tickets.GET("/:id", handlers.GetTicket)
			tickets.POST("", handlers.CreateTicket)
			tickets.POST("/:id/reply", handlers.ReplyTicket)
			tickets.POST("/:id/replies", handlers.ReplyTicket)
			tickets.PUT("/:id", handlers.CloseTicket)
		}
		ticketsAdmin := api.Group("/tickets/admin")
		ticketsAdmin.Use(middleware.AuthMiddleware())
		ticketsAdmin.Use(middleware.AdminMiddleware())
		{
			ticketsAdmin.GET("/all", handlers.GetAdminTickets)
			ticketsAdmin.GET("/statistics", handlers.GetAdminTicketStatistics)
			ticketsAdmin.GET("/email-logs", handlers.GetTicketEmailLogs)
			ticketsAdmin.GET("/:id", handlers.GetAdminTicket)
			ticketsAdmin.PUT("/:id", handlers.UpdateTicketStatus)
		}

		devices := api.Group("/devices")
		devices.Use(middleware.AuthMiddleware())
		{
			devices.GET("", handlers.GetDevices)
			devices.DELETE("/:id", handlers.DeleteDevice)
		}

		api.GET("/invites/validate/:code", handlers.ValidateInviteCode)

		invites := api.Group("/invites")
		invites.Use(middleware.AuthMiddleware())
		{
			invites.GET("", handlers.GetInviteCodes)
			invites.POST("", handlers.CreateInviteCode)
			invites.GET("/stats", handlers.GetInviteStats)
			invites.GET("/reward-settings", handlers.GetRewardSettings)
			invites.GET("/my-codes", handlers.GetMyInviteCodes)
			// 邀请记录明细（含奖励到账状态）：用户端「邀请记录」表格的数据来源
			invites.GET("/records", handlers.GetMyInviteRecords)
			invites.PUT("/:id", handlers.UpdateInviteCode)
			invites.DELETE("/:id", handlers.DeleteInviteCode)
		}

		recharge := api.Group("/recharge")
		recharge.Use(middleware.AuthMiddleware())
		{
			recharge.GET("", handlers.GetRechargeRecords)
			recharge.GET("/status/:orderNo", handlers.GetRechargeStatusByNo)
			rechargeAdmin := recharge.Group("/admin")
			rechargeAdmin.Use(middleware.AdminMiddleware())
			{
				rechargeAdmin.GET("", handlers.GetAdminRechargeRecords)
			}
			recharge.GET("/:id", handlers.GetRechargeRecord)
			recharge.POST("", handlers.CreateRecharge)
			recharge.POST("/:id/cancel", handlers.CancelRecharge)
		}

		// 已合并到 admin 组中处理，移除公共路由

		// 知识库 - 用户端
		knowledge := api.Group("/knowledge")
		{
			knowledge.GET("/categories", handlers.GetKnowledgeCategories)
			knowledge.GET("/articles", handlers.GetKnowledgeArticles)
			knowledge.GET("/articles/:id", handlers.GetKnowledgeArticle)
		}

		// 促销活动 - 用户端
		api.GET("/promotions/active", handlers.GetActivePromotions)
		api.POST("/promotions/:id/participate", middleware.AuthMiddleware(), handlers.ParticipatePromotion)
		api.GET("/promotions/my-participations", middleware.AuthMiddleware(), handlers.GetMyPromotionParticipations)
		api.GET("/promotions/available-discounts", middleware.AuthMiddleware(), handlers.GetAvailablePromotionDiscounts)

		api.GET("/software-config", handlers.GetSoftwareConfig)
		api.GET("/software/versions", handlers.GetSoftwareVersions)
		api.GET("/software/min-version", handlers.GetSoftwareMinVersion)
		// 自研客户端更新检查用：由服务器代查 GitHub（App 在国内直连 api.github.com 常失败，镜像又不代理 API）
		api.GET("/software/latest", handlers.SoftwareLatest)
		api.GET("/download/resolve", handlers.ResolveDownload)
		api.GET("/download/gh", handlers.GitHubResolve)

		api.GET("/mobile-config", handlers.GetMobileConfig)
		softwareConfig := api.Group("/software-config")
		softwareConfig.Use(middleware.AuthMiddleware())
		softwareConfig.Use(middleware.AdminMiddleware())
		{
			softwareConfig.PUT("", handlers.UpdateSoftwareConfig)
		}

		paymentConfig := api.Group("/payment-config")
		paymentConfig.Use(middleware.AuthMiddleware())
		paymentConfig.Use(middleware.AdminMiddleware())
		{
			paymentConfig.GET("", handlers.GetPaymentConfig)
			paymentConfig.POST("", handlers.CreatePaymentConfig)
			paymentConfig.PUT("/:id", handlers.UpdatePaymentConfig)
			paymentConfig.DELETE("/:id", handlers.DeletePaymentConfig)
			paymentConfig.POST("/bulk-enable", handlers.BulkEnablePaymentConfigs)
			paymentConfig.POST("/bulk-disable", handlers.BulkDisablePaymentConfigs)
			paymentConfig.POST("/bulk-delete", handlers.BulkDeletePaymentConfigs)
		}

		settings := api.Group("/settings")
		{
			settings.GET("/public-settings", handlers.GetPublicSettings)
		}

		statistics := api.Group("/statistics")
		statistics.Use(middleware.AuthMiddleware())
		statistics.Use(middleware.AdminMiddleware())
		{
			statistics.GET("", handlers.GetStatistics)
			statistics.GET("/revenue", handlers.GetRevenueChart)
			statistics.GET("/users", handlers.GetUserStatistics)
			statistics.GET("/user-trend", handlers.GetUserTrend)
			statistics.GET("/revenue-trend", handlers.GetRevenueTrend)
			statistics.GET("/regions", handlers.GetRegionStats)
		}

		admin := api.Group("/admin")
		admin.Use(middleware.AuthMiddleware())
		admin.Use(middleware.AdminMiddleware())
		admin.Use(middleware.NoStoreMiddleware())
		{
			admin.GET("/dashboard", handlers.GetDashboard)
			admin.GET("/stats", handlers.GetDashboard)
			admin.GET("/users/recent", handlers.GetRecentUsers)
			admin.GET("/orders/recent", handlers.GetRecentOrders)
			admin.GET("/users/abnormal", handlers.GetAbnormalUsers)
			admin.POST("/users/abnormal/:id/mark-normal", handlers.MarkUserNormal)

			admin.GET("/users", handlers.GetUsers)
			// 使用状态：第三方客户端不会发心跳，这里聚合「订阅拉取 + 节点侧按用户上报」推断
			admin.GET("/activity/summary", handlers.GetActivitySummary)
			admin.GET("/users/:id/activity", handlers.GetUserActivity)
			admin.POST("/users", handlers.CreateUser)
			admin.GET("/users/:id", handlers.GetUser)
			admin.GET("/users/:id/details", handlers.GetUserDetails)
			admin.GET("/users/:id/checkin-logs", handlers.GetUserCheckinLogs)
			admin.GET("/users/:id/checkin-logs/export", handlers.ExportUserCheckinLogs)
			admin.PUT("/users/:id", handlers.UpdateUser)
			admin.PUT("/users/:id/status", handlers.UpdateUserStatus)
			admin.POST("/users/:id/unlock-login", handlers.UnlockUserLogin)
			admin.DELETE("/users/:id", handlers.DeleteUser)
			admin.POST("/users/:id/reset-password", handlers.ResetPassword)
			admin.POST("/users/:id/login-as", handlers.LoginAsUser)
			admin.POST("/users/batch-delete", handlers.BatchDeleteUsers)
			admin.POST("/users/batch-enable", handlers.BatchEnableUsers)
			admin.POST("/users/batch-disable", handlers.BatchDisableUsers)
			admin.POST("/users/batch-send-subscription-email", handlers.BatchSendSubEmail)
			admin.POST("/users/batch-expire-reminder", handlers.BatchSendExpireReminder)
			admin.POST("/users/send-email", handlers.SendEmailToUser)

			admin.GET("/orders", handlers.GetAdminOrders)
			admin.PUT("/orders/:id", handlers.UpdateAdminOrder)
			admin.DELETE("/orders/:id", handlers.DeleteAdminOrder)
			admin.GET("/orders/export", handlers.ExportOrders)
			admin.GET("/orders/statistics", handlers.GetOrderStatistics)
			admin.POST("/orders/bulk-mark-paid", handlers.BulkMarkOrdersPaid)
			admin.POST("/orders/bulk-cancel", handlers.BulkCancelOrders)
			admin.POST("/orders/batch-delete", handlers.BatchDeleteOrders)

			admin.GET("/packages", handlers.GetAdminPackages)
			admin.POST("/packages", handlers.CreatePackage)
			admin.PUT("/packages/:id", handlers.UpdatePackage)
			admin.DELETE("/packages/:id", handlers.DeletePackage)

			admin.GET("/nodes", handlers.GetAdminNodes)
			admin.GET("/nodes/stats", handlers.GetNodeStats)
			// 节点校验日志（两层防御的可观测面）：只读，最近 N 条已丢弃/已剔除节点
			admin.GET("/nodes/validation-logs", handlers.GetNodeValidationLogs)
			admin.POST("/nodes", handlers.CreateNode)
			admin.POST("/nodes/import-links", handlers.ImportNodeLinks)
			admin.GET("/nodes/:id/link", handlers.GetNodeLink)
			admin.PUT("/nodes/:id", handlers.UpdateNode)
			admin.DELETE("/nodes/:id", handlers.DeleteNode)
			admin.POST("/nodes/:id/test", handlers.TestNode)
			admin.POST("/nodes/batch-test", handlers.BatchTestNodes)
			admin.GET("/nodes/batch-test/status", handlers.GetNodesBatchTestStatus)
			admin.POST("/nodes/import-subscription", handlers.ImportNodeSubscription)
			admin.POST("/nodes/batch-delete", handlers.BatchDeleteNodes)
			admin.POST("/nodes/selfhost", handlers.CreateSelfHostNode)
			admin.GET("/nodes/selfhost", handlers.GetSelfHostNodes)
			admin.GET("/nodes/selfhost/:id", handlers.GetSelfHostNodeStatus)
			admin.POST("/nodes/disable-timeout", handlers.DisableTimeoutNodes)
			admin.POST("/nodes/enable-all", handlers.EnableAllNodes)

			admin.GET("/custom-nodes", handlers.GetCustomNodes)
			admin.GET("/custom-nodes/:id/users", handlers.GetCustomNodeUsers)
			admin.PUT("/custom-nodes/user-quota/:nodeId/:userId", handlers.UpdateUserCustomNodeQuota)
			admin.POST("/custom-nodes/batch-users", handlers.BatchGetCustomNodeUsers)
			admin.POST("/custom-nodes", handlers.CreateCustomNode)
			admin.POST("/custom-nodes/import-links", handlers.ImportCustomNodeLinks)
			admin.POST("/custom-nodes/import-subscription", handlers.ImportCustomNodeSubscription)
			admin.GET("/custom-nodes/subscriptions", handlers.ListCustomNodeSubscriptions)
			admin.POST("/custom-nodes/delete-subscription", handlers.DeleteCustomNodeSubscription)
			admin.POST("/custom-nodes/batch-delete", handlers.BatchDeleteCustomNodes)
			admin.POST("/custom-nodes/batch-assign", handlers.BatchAssignCustomNodes)
			admin.POST("/custom-nodes/batch-unassign", handlers.BatchUnassignCustomNodes)
			admin.POST("/custom-nodes/migrate-assignments", handlers.MigrateCustomNodeAssignments)
			admin.POST("/custom-nodes/batch-test", handlers.BatchTestCustomNodes)
			admin.GET("/custom-nodes/batch-test/status", handlers.GetCustomNodesBatchTestStatus)
			admin.POST("/custom-nodes/disable-timeout", handlers.DisableTimeoutCustomNodes)
			admin.POST("/custom-nodes/enable-all", handlers.EnableAllCustomNodes)
			admin.POST("/custom-nodes/selfhost/deploy", handlers.DeploySelfHostVPS)
			// 订阅域名池（系统设置 → 订阅域名池）：一键建站点 + 签证书 + 重载 nginx + 写配置
			admin.GET("/services/config", handlers.AdminGetServiceConfig)
			admin.PUT("/services/config", handlers.AdminUpdateServiceConfig)
			admin.GET("/services/orders", handlers.AdminGetServiceOrders)
			admin.GET("/services/orders/stats", handlers.AdminServiceOrderStats)
			admin.GET("/domains/pool", handlers.GetDomainPool)
			admin.POST("/domains/pool/configure", handlers.ConfigureDomainPool)
			admin.POST("/domains/pool/primary", handlers.SetDomainPoolPrimary)
			admin.POST("/domains/pool/remove", handlers.RemoveDomainFromPool)
			admin.POST("/domains/pool/renew", handlers.RenewDomainPool)
			admin.POST("/custom-nodes/selfhost/deploy-domain", handlers.DeploySelfHostVPSDomain)
			admin.GET("/custom-nodes/selfhost/saved-vps", handlers.GetSavedSelfHostVPS)
			admin.DELETE("/custom-nodes/selfhost/saved-vps", handlers.DeleteSavedSelfHostVPS)
			admin.POST("/custom-nodes/selfhost/saved-vps/batch-delete", handlers.BatchDeleteSavedSelfHostVPS)
			admin.POST("/custom-nodes/selfhost/:id/manage", handlers.SelfHostBatchManage)
			admin.POST("/custom-nodes/selfhost/batch-manage", handlers.SelfHostBatchManageMany)
			admin.POST("/custom-nodes/selfhost/:id/traffic-limit", handlers.SelfHostTrafficLimit)
			admin.POST("/custom-nodes/selfhost/:id/reset-traffic", handlers.SelfHostResetTraffic)
			admin.POST("/custom-nodes/selfhost/:id/update-ssh", handlers.SelfHostUpdateSSH)
			admin.GET("/custom-nodes/selfhost", handlers.GetSelfHostNodes)
			admin.GET("/custom-nodes/selfhost/:id", handlers.GetSelfHostNodeStatus)
			admin.POST("/custom-nodes/:id/test", handlers.TestCustomNode)
			admin.GET("/custom-nodes/:id/link", handlers.GetCustomNodeLink)
			admin.PUT("/custom-nodes/:id", handlers.UpdateCustomNode)
			admin.DELETE("/custom-nodes/:id", handlers.DeleteCustomNode)

			admin.GET("/users/:id/custom-nodes", handlers.GetUserCustomNodes)
			admin.POST("/users/:id/custom-nodes", handlers.AssignCustomNodeToUser)
			admin.DELETE("/users/:id/custom-nodes/:node_id", handlers.UnassignCustomNodeFromUser)

			admin.PUT("/tickets/:id/status", handlers.UpdateTicketStatus)

			admin.GET("/devices/stats", handlers.GetDeviceStats)

			admin.GET("/statistics", handlers.GetStatistics)
			admin.GET("/statistics/user-trend", handlers.GetUserTrend)
			admin.GET("/statistics/revenue-trend", handlers.GetRevenueTrend)
			admin.GET("/statistics/regions", handlers.GetRegionStats)

			admin.GET("/settings", handlers.GetAdminSettings)
			admin.PUT("/settings/general", handlers.UpdateGeneralSettings)
			admin.PUT("/settings/registration", handlers.UpdateRegistrationSettings)
			admin.PUT("/settings/notification", handlers.UpdateNotificationSettings)
			admin.PUT("/settings/announcement", handlers.UpdateAnnouncementSettings)
			admin.PUT("/settings/security", handlers.UpdateSecuritySettings)
			admin.PUT("/settings/theme", handlers.UpdateThemeSettings)
			admin.PUT("/settings/invite", handlers.UpdateInviteSettings)
			admin.PUT("/settings/admin-notification", handlers.UpdateAdminNotificationSystemSettings)
			admin.POST("/settings/admin-notification/test/email", handlers.TestAdminEmailNotification)
			admin.POST("/settings/admin-notification/test/telegram", handlers.TestAdminTelegramNotification)
			admin.POST("/settings/admin-notification/test/bark", handlers.TestAdminBarkNotification)
			admin.PUT("/settings/node_health", handlers.UpdateNodeHealthSettings)
			admin.PUT("/settings/backup", handlers.UpdateBackupSettings)
			admin.PUT("/settings/repo-sync", handlers.UpdateRepoSyncSettings)
			admin.GET("/repo-sync/status", handlers.GetRepoSyncStatus)
			admin.POST("/repo-sync/test", handlers.TestRepoSyncConnection)
			admin.POST("/repo-sync/run", handlers.RunRepoSync)
			admin.PUT("/settings/protocol-filter", handlers.UpdateProtocolFilterSettings)
			admin.GET("/settings/geoip/status", handlers.GetGeoIPStatus)
			admin.POST("/settings/geoip/update", handlers.UpdateGeoIPDatabase)
			admin.POST("/settings/geoip/switch", handlers.SwitchGeoIPDatabase)
			admin.POST("/settings/cache/flush", handlers.FlushCache)

			admin.GET("/profile", handlers.GetAdminProfile)
			admin.PUT("/profile", handlers.UpdateAdminProfile)
			admin.POST("/change-password", handlers.ChangePassword)
			admin.GET("/login-history", handlers.GetLoginHistory)
			admin.GET("/security-settings", handlers.GetSecuritySettings)
			admin.PUT("/security-settings", handlers.UpdateAdminSecuritySettings)
			admin.GET("/notification-settings", handlers.GetNotificationSettings)
			admin.PUT("/notification-settings", handlers.UpdateAdminNotificationSettings)

			admin.GET("/subscriptions", handlers.GetAdminSubscriptions)
			admin.PUT("/subscriptions/:id", handlers.UpdateSubscription)
			admin.POST("/subscriptions/:id/reset", handlers.ResetSubscription)
			admin.POST("/subscriptions/:id/extend", handlers.ExtendSubscription)
			admin.GET("/subscriptions/:id/devices", handlers.GetSubscriptionDevices)
			admin.POST("/subscriptions/user/:id/reset-all", handlers.ResetUserSubscription)
			admin.POST("/subscriptions/user/:id/send-email", handlers.SendSubscriptionEmail)
			admin.DELETE("/subscriptions/user/:id/delete-all", handlers.ClearUserDevices)
			admin.DELETE("/devices/:id", handlers.RemoveDevice)
			admin.POST("/devices/batch-delete", handlers.BatchDeleteDevices)
			admin.GET("/subscriptions/export", handlers.ExportSubscriptions)
			admin.POST("/subscriptions/batch-clear-devices", handlers.BatchClearDevices)
			admin.POST("/subscriptions/batch-delete", handlers.BatchDeleteSubscriptions)
			admin.POST("/subscriptions/batch-enable", handlers.BatchEnableSubscriptions)
			admin.POST("/subscriptions/batch-disable", handlers.BatchDisableSubscriptions)
			admin.POST("/subscriptions/batch-reset", handlers.BatchResetSubscriptions)
			admin.POST("/subscriptions/batch-send-email", handlers.BatchSendAdminSubEmail)
			admin.GET("/subscriptions/expiring", handlers.GetExpiringSubscriptions)

			admin.GET("/config-update/status", handlers.GetConfigUpdateStatus)
			admin.GET("/config-update/config", handlers.GetConfigUpdateConfig)
			admin.PUT("/config-update/config", handlers.UpdateConfigUpdateConfig)
			admin.POST("/config-update/start", handlers.StartConfigUpdate)
			admin.POST("/config-update/stop", handlers.StopConfigUpdate)
			admin.POST("/config-update/test", handlers.TestConfigUpdate)
			admin.GET("/config-update/logs", handlers.GetConfigUpdateLogs)
			admin.POST("/config-update/logs/clear", handlers.ClearConfigUpdateLogs)
			admin.GET("/config-update/logs/stream", handlers.StreamConfigUpdateLogs)

			admin.GET("/invites", handlers.GetAdminInvites)
			admin.GET("/invite-relations", handlers.GetAdminInviteRelations)
			admin.GET("/invite-statistics", handlers.GetAdminInviteStatistics)
			// 邀请人维度列表 + 明细（后台「邀请管理」单表 + 抽屉）
			admin.GET("/invite-inviters", handlers.GetAdminInviteInviters)
			admin.GET("/invite-inviters/:id", handlers.GetAdminInviterDetail)
			admin.POST("/invites/batch-delete", handlers.BatchDeleteInviteCodes)
			admin.POST("/invite-relations/batch-delete", handlers.BatchDeleteInviteRelations)

			admin.GET("/user-levels", handlers.GetAdminUserLevels)
			admin.POST("/user-levels", handlers.CreateUserLevel)
			admin.PUT("/user-levels/:id", handlers.UpdateUserLevel)
			admin.DELETE("/user-levels/:id", handlers.DeleteUserLevel)

			admin.GET("/email-queue", handlers.GetAdminEmailQueue)
			admin.GET("/email-queue/statistics", handlers.GetEmailQueueStatistics)
			admin.GET("/email-queue/:id", handlers.GetEmailQueueDetail)
			admin.DELETE("/email-queue/:id", handlers.DeleteEmailFromQueue)
			admin.POST("/email-queue/:id/retry", handlers.RetryEmailFromQueue)
			admin.POST("/email-queue/clear", handlers.ClearEmailQueue)

			admin.GET("/email-config", handlers.GetAdminEmailConfig)
			admin.POST("/email-config", handlers.UpdateEmailConfig)
			admin.GET("/configs", handlers.GetSystemConfigs)
			admin.POST("/configs", handlers.CreateSystemConfig)
			admin.PUT("/configs/:key", handlers.UpdateSystemConfig)
			admin.DELETE("/configs/:key", handlers.DeleteSystemConfig)

			admin.POST("/upload", handlers.UploadFile)

			admin.POST("/config-update", handlers.UpdateSubscriptionConfig)

			admin.GET("/monitoring/system", handlers.GetSystemInfo)
			admin.GET("/monitoring/database", handlers.GetDatabaseStats)

			admin.POST("/backup", handlers.CreateBackup)
			admin.GET("/backups", handlers.ListBackups)
			admin.POST("/backup/test-gitee", handlers.TestGiteeConnection)
			admin.POST("/backup/test-github", handlers.TestGitHubConnection)
			admin.GET("/backup/upload-status/:taskId", handlers.GetUploadStatus)
			admin.GET("/backup/remote/list", handlers.ListRemoteBackupContents)
			admin.POST("/backup/restore", handlers.RestoreBackup)

			// 日志全局搜索：一个搜索框搜出某用户跨 7 类日志的全部记录
			admin.GET("/logs/global-search", handlers.GetGlobalLogSearch)
			admin.GET("/logs/audit", handlers.GetAuditLogs)
			admin.GET("/dashboard/activity", handlers.GetDashboardActivity)
			admin.GET("/logs/login-attempts", handlers.GetLoginAttempts)
			admin.GET("/system-logs", handlers.GetSystemLogs)
			admin.GET("/logs-stats", handlers.GetLogsStats)
			admin.GET("/export-logs", handlers.ExportLogs)
			admin.POST("/clear-logs", handlers.ClearLogs)

			// 数据清理：手动清理 + 自动清理保留天数配置
			admin.POST("/cleanup/:type", handlers.CleanupData)
			admin.GET("/cleanup/retention", handlers.GetCleanupRetention)
			admin.PUT("/cleanup/retention", handlers.UpdateCleanupRetention)

			// 知识库管理
			admin.GET("/knowledge/categories", handlers.GetAdminKnowledgeCategories)
			admin.POST("/knowledge/categories", handlers.CreateKnowledgeCategory)
			admin.PUT("/knowledge/categories/:id", handlers.UpdateKnowledgeCategory)
			admin.DELETE("/knowledge/categories/:id", handlers.DeleteKnowledgeCategory)
			admin.GET("/knowledge/articles", handlers.GetAdminKnowledgeArticles)
			admin.POST("/knowledge/articles", handlers.CreateKnowledgeArticle)
			admin.PUT("/knowledge/articles/:id", handlers.UpdateKnowledgeArticle)
			admin.DELETE("/knowledge/articles/:id", handlers.DeleteKnowledgeArticle)

			// 促销活动管理
			admin.GET("/promotions", handlers.GetAdminPromotions)
			admin.POST("/promotions", handlers.CreatePromotion)
			admin.PUT("/promotions/:id", handlers.UpdatePromotion)
			admin.DELETE("/promotions/:id", handlers.DeletePromotion)

			// 用户行为分析
			admin.GET("/analytics/users", handlers.GetUserAnalytics)
			admin.GET("/analytics/retention", handlers.GetRetentionAnalytics)
			admin.GET("/analytics/churn", handlers.GetChurnWarning)
			admin.GET("/analytics/devices", handlers.GetDeviceAnalytics)
			// 设备/客户端使用分析（用户分析页「设备与客户端使用」区块）：
			// 分组统计 → 明细（抽屉）→ 对非官方客户端用户批量发升级提醒邮件
			admin.GET("/analytics/device-usage", handlers.GetDeviceUsageAnalytics)
			admin.GET("/analytics/device-usage/detail", handlers.GetDeviceUsageDetail)
			// 按用户视角：一个用户一行（谁在用哪个软件/版本），可直接发升级通知
			admin.GET("/analytics/device-usage/users", handlers.GetDeviceUsageUsers)
			admin.POST("/analytics/device-usage/notify-upgrade", handlers.NotifyClientUpgrade)
			admin.GET("/analytics/revenue", handlers.GetRevenueAnalytics)

			// 邮件模板
			admin.GET("/email-templates", handlers.GetEmailTemplates)
			admin.GET("/email-templates/:name", handlers.GetEmailTemplateByName)

			// 日志管理
			admin.GET("/logs/registration", handlers.GetRegistrationLogs)
			admin.GET("/logs/subscription", handlers.GetSubscriptionLogs)
			admin.GET("/logs/balance", handlers.GetBalanceLogs)
			admin.GET("/logs/commission", handlers.GetCommissionLogs)
			admin.GET("/logs/subscription-reset", handlers.GetSubscriptionResetLogs)
			admin.GET("/logs/email", handlers.GetEmailLogs)

			// 阿里云盘自动填充
			admin.GET("/cloud/config", handlers.GetCloudConfig)
			admin.POST("/cloud/config", handlers.SaveCloudConfig)
			admin.POST("/cloud/sync", handlers.CloudSync)
			admin.GET("/cloud/sync/status", handlers.CloudSyncStatus)
			admin.GET("/cloud/versions", handlers.CloudVersions)
		}
	}

	r.NoRoute(func(c *gin.Context) {
		path := c.Request.URL.Path
		if len(path) >= 4 && path[:4] == "/api" {
			utils.ErrorResponse(c, http.StatusNotFound, "API endpoint not found", nil)
			return
		}
		// SPA 入口不缓存：资源文件本身带 hash 可长缓存，但 index.html 必须总是最新的
		c.Header("Cache-Control", "no-cache, no-store, must-revalidate")
		c.File("./frontend/dist/index.html")
	})

	return r
}

// trustedProxiesForGin 返回 Gin 引擎应信任的代理列表（与 utils.InitTrustedProxies 同源）。
// 空列表表示不信任任何代理（Gin 会把 ClientIP() 视为直连地址）。
func trustedProxiesForGin() []string {
	raw := ""
	if config.AppConfig != nil {
		raw = config.AppConfig.TrustedProxies
	}
	if strings.TrimSpace(raw) == "" {
		raw = os.Getenv("TRUSTED_PROXIES")
	}
	if strings.TrimSpace(raw) == "" {
		raw = "127.0.0.1,::1"
	}
	parts := make([]string, 0, 4)
	for _, item := range strings.Split(raw, ",") {
		if item = strings.TrimSpace(item); item != "" {
			parts = append(parts, item)
		}
	}
	return parts
}

// serveUploadFile 提供 uploads 下的公开文件，拒绝敏感子目录与数据库文件。
func serveUploadFile(c *gin.Context) {
	rel := strings.TrimPrefix(path.Clean("/"+c.Param("filepath")), "/")
	if rel == "" || rel == "." || strings.Contains(rel, "..") || !isPublicUploadPath(rel) {
		c.Status(http.StatusNotFound)
		return
	}
	root := "uploads"
	if cfg := config.AppConfig; cfg != nil && cfg.UploadDir != "" {
		root = cfg.UploadDir
	}
	c.Header("X-Content-Type-Options", "nosniff")
	c.File(filepath.Join(root, filepath.FromSlash(rel)))
}

// isPublicUploadPath 上传目录的公开白名单：敏感子目录与数据库/备份文件一律不公开。
func isPublicUploadPath(rel string) bool {
	first := rel
	if i := strings.IndexByte(rel, '/'); i >= 0 {
		first = rel[:i]
	}
	switch first {
	case "backups", "config", "repo_sync", "geoip", "logs", ".selfcheck":
		return false
	}
	switch strings.ToLower(filepath.Ext(rel)) {
	case ".db", ".sqlite", ".sqlite3", ".db3", ".bak", ".log":
		return false
	}
	return true
}
