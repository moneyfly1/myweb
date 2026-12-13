package handlers

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"cboard-go/internal/core/database"
	"cboard-go/internal/middleware"
	"cboard-go/internal/models"
	"cboard-go/internal/services/config_update"
	"cboard-go/internal/services/device"
	"cboard-go/internal/utils"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func GetCurrentUserXBoardCompat(c *gin.Context) {
	user, ok := getCurrentUserOrError(c)
	if !ok {
		return
	}

	lastLoginStr := utils.FormatNullTimeBeijing(user.LastLogin)

	responseData := gin.H{
		"id":          user.ID,
		"username":    user.Username,
		"email":       user.Email,
		"is_active":   user.IsActive,
		"is_verified": user.IsVerified,
		"is_admin":    user.IsAdmin,
		"balance":     user.Balance,
		"created_at":  utils.FormatBeijingTime(user.CreatedAt),
		"last_login":  lastLoginStr,
	}

	if user.Nickname.Valid {
		responseData["nickname"] = user.Nickname.String
	}
	if user.Avatar.Valid {
		responseData["avatar"] = user.Avatar.String
		responseData["avatar_url"] = user.Avatar.String
	}

	c.JSON(http.StatusOK, responseData)
}

func GetUserSubscriptionXBoardCompat(c *gin.Context) {
	// 订阅内容必须实时反映节点增删，禁止任何客户端/代理缓存
	c.Header("Cache-Control", "no-store, no-cache, must-revalidate")
	c.Header("Pragma", "no-cache")

	user, ok := middleware.GetCurrentUser(c)
	if !ok {
		utils.ErrorResponse(c, http.StatusUnauthorized, "未登录", nil)
		return
	}

	db := database.GetDB()
	var subscription models.Subscription
	if err := db.Where("user_id = ?", user.ID).First(&subscription).Error; err != nil {
		if !user.IsActive {
			c.JSON(http.StatusOK, gin.H{
				"account_disabled": true,
				"is_active":        false,
				"status":           "disabled",
			})
			return
		}
		c.JSON(http.StatusOK, gin.H{})
		return
	}

	urls := getMultiClientSubscriptionURLs(c, subscription.SubscriptionURL)

	clashURL := urls["clash_url"].(string)
	universalURL := urls["universal_url"].(string)

	expiryDate := ""
	if !subscription.ExpireTime.IsZero() {
		expiryDate = utils.FormatBeijingRFC3339(subscription.ExpireTime)
	}

	remainingDays := 0
	isExpired := false
	if !subscription.ExpireTime.IsZero() {
		remainingDays, isExpired = utils.RemainingDays(subscription.ExpireTime, utils.GetBeijingTime())
	}

	onlineDevices, _ := device.CountRecentDevices(db, subscription.ID, device.DisplayWindow)

	responseData := gin.H{
		"subscribe_url":   clashURL,     // XBoard 期望的字段名
		"universal_url":   universalURL, // 通用订阅 URL
		"expire_time":     expiryDate,   // ISO 8601 格式
		"expiryDate":      expiryDate,   // 兼容字段
		"device_limit":    subscription.DeviceLimit,
		"current_devices": int(onlineDevices),
		"remaining_days":  remainingDays,
		"is_expired":      isExpired,
		"status":          subscription.Status,
		"is_active":       subscription.IsActive,
	}
	// 备用订阅地址（主域名之外的其它域名，同一 token、同一份配置）：
	// 官网/主域名在某些地区被墙时，客户端可逐个尝试，不必换 token、不必找客服。
	if list, ok := urls["subscribe_urls"].([]string); ok && len(list) > 1 {
		responseData["subscribe_urls"] = list
	}
	if list, ok := urls["universal_urls"].([]string); ok && len(list) > 1 {
		responseData["universal_urls"] = list
	}

	// 账号被禁用（管理员封禁 users.is_active=false）→ 订阅信息按「已停用」
	// 返回，客户端据此判定受限并给出「联系客服」提示，而不是误判为可用；
	// 订阅拉取接口本身也会因账号异常返回失效节点（双重拦截）。
	if !user.IsActive {
		responseData["status"] = "disabled"
		responseData["is_active"] = false
		responseData["account_disabled"] = true
	}

	c.JSON(http.StatusOK, responseData)
}

func GetClientSubscribeXBoardCompat(c *gin.Context) {
	// 订阅内容必须实时反映节点增删，禁止任何客户端/代理缓存
	c.Header("Cache-Control", "no-store, no-cache, must-revalidate")
	c.Header("Pragma", "no-cache")

	if shouldBlockBrowserSubscriptionAccess(c) {
		respondEmptySubscriptionForBrowser(c)
		return
	}

	token := c.Query("token")
	if token == "" {
		utils.ErrorResponse(c, http.StatusBadRequest, "缺少 token 参数", nil)
		return
	}

	subType := c.Query("type")
	if subType == "" {
		subType = c.Query("format")
	}
	if subType == "" {
		// 根据 User-Agent 自动检测客户端类型
		ua := c.GetHeader("User-Agent")
		subType = detectClientType(ua)
	}

	db := database.GetDB()
	baseURL := utils.GetBuildBaseURL(c.Request, db)
	var subscription models.Subscription
	if err := db.Where("subscription_url = ?", token).First(&subscription).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// 旧地址/无效地址也回可解析的占位节点（否则客户端更新失败会继续用旧节点）
			message, revoked := revokedSubscriptionMessage(db, token)
			if !revoked {
				message = "订阅地址无效或已失效，请到官网复制最新地址"
			}
			c.String(200, GeneratePlaceholderConfig(subType, baseURL, message))
			return
		}
		c.String(200, GeneratePlaceholderConfig(subType, baseURL, "订阅查询失败，请稍后重试"))
		return
	}

	// 验证订阅状态
	now := utils.GetBeijingTime()
	isExpired := subscription.ExpireTime.Before(now)
	isInactive := !subscription.IsActive || subscription.Status != "active"

	var user models.User
	var isSpecialValid bool
	if err := db.First(&user, subscription.UserID).Error; err == nil {
		isSpecialValid = user.SpecialNodeExpiresAt.Valid && user.SpecialNodeExpiresAt.Time.After(now)
	}

	if isExpired && !isSpecialValid {
		content, _, _ := config_update.NewConfigUpdateService().GenerateClientConfig(token, utils.GetRealClientIP(c), c.GetHeader("User-Agent"), subType, extractMFHeaders(c))
		if strings.TrimSpace(content) != "" {
			c.String(200, content)
			return
		}
		c.String(200, GeneratePlaceholderConfig(subType, baseURL,
			fmt.Sprintf("订阅已过期（%s 到期），请续费", utils.FormatBeijingLayout(subscription.ExpireTime, DateFormat))))
		return
	}
	if isInactive {
		c.String(200, GeneratePlaceholderConfig(subType, baseURL, "订阅已被禁用或状态异常，请联系客服"))
		return
	}

	clientIP := utils.GetRealClientIP(c)
	userAgent := c.GetHeader("User-Agent")
	xbMfHeaders := extractMFHeaders(c)

	// 设备管理
	deviceManager := device.NewDeviceManager()
	mfHeaders := extractMFHeaders(c)
	_, deviceExists, _ := deviceManager.FindExistingDeviceWithHeaders(subscription.ID, userAgent, clientIP, mfHeaders)

	// 被踢下线检查：该设备曾被从设备列表删除（软删 + KickedAt）。
	// 见 ResolveKickGate：设备已在列表 → 放行；名额未满 → 自动恢复并放行；
	// 名额已满 → 才 403（旧的"永久黑名单"语义已废弃）。
	kickGate, kickErr := deviceManager.ResolveKickGate(subscription.ID, subscription.DeviceLimit, user.SpecialNodeUnlimitedDevices, userAgent, clientIP, mfHeaders)
	if kickErr != nil {
		log.Printf("failed to resolve kick gate: %v", kickErr)
	}
	if kickGate.Blocked {
		utils.CreateBusinessLogAsync(c, "subscription_pull_device_kicked", "订阅拉取: 设备被移除且名额已满，拒绝", "warning",
			map[string]interface{}{"subscription_id": subscription.ID, "device_id": kickGate.DeviceID, "reason": kickGate.Reason})
		c.String(200, GeneratePlaceholderConfig(subType, baseURL, kickedDeviceFullMessage(&subscription)))
		return
	}
	if kickGate.Revived {
		utils.CreateBusinessLogAsync(c, "device_auto_revive", "订阅拉取: 已自动恢复被移除的设备（名额未满）", "info",
			map[string]interface{}{"subscription_id": subscription.ID, "device_id": kickGate.DeviceID})
	}

	count, _ := device.CountOnlineDevices(db, subscription.ID)

	shouldRecord := true
	if !deviceExists && !user.SpecialNodeUnlimitedDevices {
		// 上限 0 = 拒绝：不登记新设备
		if subscription.DeviceLimit == 0 ||
			(subscription.DeviceLimit > 0 && int(count) >= subscription.DeviceLimit) {
			shouldRecord = false
		}
	}

	if shouldRecord {
		go func(subID, userID uint, ua, ip string, mfh map[string]string) {
			deviceManager.RecordDeviceAccessWithHeaders(subID, userID, ua, ip, subType, mfh)
			// 使用状态（XBoard 兼容入口拉订阅 = 客户端仍然活着）
			markSubscriptionFetchAsync(userID, ua, ip, subType)
		}(subscription.ID, subscription.UserID, userAgent, clientIP, xbMfHeaders)

		go func(subID uint) {
			db.Model(&models.Subscription{}).Where("id = ?", subID).
				UpdateColumn(fmt.Sprintf("%s_count", safeSubTypeForDB(subType)), gorm.Expr(fmt.Sprintf("%s_count + 1", safeSubTypeForDB(subType))))
		}(subscription.ID)

		// 记录订阅访问日志（与 GetSubscriptionConfig / GetUniversalSubscription 对齐，
		// 覆盖 XBoard 兼容端点 / 自研 MoneyFly 客户端等走此入口的订阅拉取）
		go func(subID, userID uint, ua, ip, st string) {
			dm := device.NewDeviceManager()
			devInfo := dm.ParseUserAgent(ua)
			logData := map[string]interface{}{
				"type":          st,
				"software_name": devInfo.SoftwareName,
				"software_ver":  devInfo.SoftwareVersion,
				"os_name":       devInfo.OSName,
				"device_name":   devInfo.DeviceName,
			}
			_ = utils.CreateSubscriptionLog(subID, userID, "access", "user", nil, ip, nil, logData,
				fmt.Sprintf("[%s] %s %s", st, devInfo.SoftwareName, devInfo.DeviceName))
		}(subscription.ID, subscription.UserID, userAgent, clientIP, subType)
	}

	// 生成配置
	configService := config_update.NewConfigUpdateService()
	var config, contentType, fileName string
	if excludedProtocols := parseExcludedProtocols(c.Query("exclude")); len(excludedProtocols) > 0 {
		config, contentType, fileName = configService.GenerateClientConfigWithExcludedProtocols(token, clientIP, userAgent, subType, excludedProtocols, mfHeaders)
	} else {
		config, contentType, fileName = configService.GenerateClientConfig(token, clientIP, userAgent, subType, mfHeaders)
	}

	subscriptionName := configService.GenerateSubscriptionName(
		configService.GetSubscriptionContext(token, clientIP, userAgent, mfHeaders),
	)
	encodedName := url.QueryEscape(fileName)

	c.Header("Content-Type", contentType)
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename*=UTF-8''%s", encodedName))
	c.Header("Subscription-Title", subscriptionName)
	c.Header("Profile-Title", subscriptionName)
	// 不发送 Subscription-Userinfo 头：去掉流量与到期时间显示，客户端只显示"更新时间: X 分钟前"
	// 更新间隔：Clash / mihomo 规范里 **单位是小时**（客户端按 小时×60 显示成分钟），
	// 所以 1 = 60 分钟。以前这里写 60 被客户端当成 60 小时 → 面板显示「3600 分钟」。
	c.Header("Profile-Update-Interval", "1")
	// 最后更新时间（Unix 时间戳）= 本次配置生成时间
	c.Header("Profile-Update-Time", fmt.Sprintf("%d", time.Now().Unix()))

	c.String(200, config)
}

// detectClientType 根据 User-Agent 检测客户端类型
func detectClientType(ua string) string {
	uaLower := strings.ToLower(ua)
	switch {
	case strings.Contains(uaLower, "moneyfly"):
		return "moneyfly"
	case strings.Contains(uaLower, "hiddify"):
		return "hiddify"
	case strings.Contains(uaLower, "clash"):
		return "clash"
	case strings.Contains(uaLower, "stash"):
		return "stash"
	case strings.Contains(uaLower, "surge"):
		return "surge"
	case strings.Contains(uaLower, "quantumult"):
		return "quantumultx"
	case strings.Contains(uaLower, "loon"):
		return "loon"
	case strings.Contains(uaLower, "sing-box") || strings.Contains(uaLower, "singbox"):
		return "singbox"
	case strings.Contains(uaLower, "shadowrocket"):
		return "shadowrocket"
	default:
		return "universal"
	}
}

func parseExcludedProtocols(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	protocols := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, part := range parts {
		protocol := strings.ToLower(strings.TrimSpace(part))
		if protocol == "" || seen[protocol] {
			continue
		}
		seen[protocol] = true
		protocols = append(protocols, protocol)
	}
	return protocols
}

// safeSubTypeForDB maps client type to the DB counter column suffix
func safeSubTypeForDB(t string) string {
	switch t {
	case "clash", "clashmeta", "stash":
		return "clash"
	case "surge":
		return "surge"
	case "shadowrocket", "quantumultx", "quantumult", "singbox", "sing-box", "loon":
		return "universal"
	default:
		return "universal"
	}
}
