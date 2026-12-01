package handlers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"cboard-go/internal/core/database"
	"cboard-go/internal/middleware"
	"cboard-go/internal/models"
	"cboard-go/internal/queue"
	"cboard-go/internal/services/activity"
	"cboard-go/internal/services/config_update"
	"cboard-go/internal/services/device"
	"cboard-go/internal/services/email"
	"cboard-go/internal/services/notification"
	"cboard-go/internal/utils"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ==========================================
// 辅助函数 (Helpers)
// ==========================================

// fetchSubscription 统一获取订阅逻辑，自动处理 404/500 响应（用户端，强制校验 userID）
func fetchSubscription(c *gin.Context, db *gorm.DB, subID string, userID uint) (*models.Subscription, bool) {
	sub, err := getSubscriptionByID(db, subID, userID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			utils.ErrorResponse(c, http.StatusNotFound, "订阅不存在", err)
		} else {
			utils.ErrorResponse(c, http.StatusInternalServerError, "获取订阅失败", err)
		}
		return nil, false
	}
	return sub, true
}

// fetchSubscriptionAdmin 管理端获取订阅，不限制 userID
func fetchSubscriptionAdmin(c *gin.Context, db *gorm.DB, subID string) (*models.Subscription, bool) {
	sub, err := getSubscriptionByIDAdmin(db, subID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			utils.ErrorResponse(c, http.StatusNotFound, "订阅不存在", err)
		} else {
			utils.ErrorResponse(c, http.StatusInternalServerError, "获取订阅失败", err)
		}
		return nil, false
	}
	return sub, true
}

// backupClashURLs 返回所有可用域名的 Clash 订阅地址（第一个是主订阅域名）。
// 域名池 = subscription_domain + subscription_backup_domains + 网站域名；
// token 相同、同一后端，某个域名被墙时前端/客户端可以换下一个。

// clashURLsFromBases 纯字符串拼装（不查库）：列表场景在循环外取一次 bases 复用，
// 否则每行都要查 system_configs（此前 subscription 管理列表每行 4~8 条 SQL）。
func clashURLsFromBases(bases []string, subURL string) []string {
	out := make([]string, 0, len(bases))
	for _, b := range bases {
		out = append(out, fmt.Sprintf("%s/api/v1/client/subscribe?token=%s&type=clash", b, subURL))
	}
	return out
}

// getSubscriptionURLs 返回通用/Clash 两个主订阅地址。
// 用订阅域名（subscription_domain）而不是网站域名：官网域名在部分地区被屏蔽时，
// 客户仍能用订阅域名更新节点；两者指向同一后端、token 通用，老地址继续有效。
func getSubscriptionURLs(c *gin.Context, subURL string) (string, string) {
	return subscriptionURLsFromBase(utils.SubscriptionBaseURL(c.Request, database.GetDB()), subURL)
}

// subscriptionURLsFromBase 纯字符串拼装（不查库），供列表循环复用同一个 base。
func subscriptionURLsFromBase(baseURL, subURL string) (string, string) {
	return fmt.Sprintf("%s/api/v1/client/subscribe?token=%s", baseURL, subURL),
		fmt.Sprintf("%s/api/v1/client/subscribe?token=%s&type=clash", baseURL, subURL)
}

// getMultiClientSubscriptionURLs 返回所有支持的客户端订阅地址
func getMultiClientSubscriptionURLs(c *gin.Context, subURL string) gin.H {
	return multiClientSubscriptionURLsFromBase(c, utils.SubscriptionBaseURL(c.Request, database.GetDB()), subURL)
}

// multiClientSubscriptionURLsFromBase 同 getMultiClientSubscriptionURLs，但 base 由调用方给，
// 列表场景在循环外算一次即可（此前每行都要查 2 次 system_configs，100 行 = 数百次查询）。
func multiClientSubscriptionURLsFromBase(c *gin.Context, baseURL, subURL string) gin.H {
	return multiClientSubscriptionURLsFromBases(baseURL, utils.SubscriptionBaseURLs(c.Request, database.GetDB()), subURL)
}

// multiClientSubscriptionURLsFromBases 与上者相同，bases 由调用方传入（列表循环外算一次）
func multiClientSubscriptionURLsFromBases(baseURL string, bases []string, subURL string) gin.H {
	h := gin.H{
		"universal_url":    fmt.Sprintf("%s/api/v1/client/subscribe?token=%s", baseURL, subURL),
		"clash_url":        fmt.Sprintf("%s/api/v1/client/subscribe?token=%s&type=clash", baseURL, subURL),
		"stash_url":        fmt.Sprintf("%s/api/v1/client/subscribe?token=%s&type=stash", baseURL, subURL),
		"surge_url":        fmt.Sprintf("%s/api/v1/client/subscribe?token=%s&type=surge", baseURL, subURL),
		"quantumultx_url":  fmt.Sprintf("%s/api/v1/client/subscribe?token=%s&type=quantumultx", baseURL, subURL),
		"loon_url":         fmt.Sprintf("%s/api/v1/client/subscribe?token=%s&type=loon", baseURL, subURL),
		"singbox_url":      fmt.Sprintf("%s/api/v1/client/subscribe?token=%s&type=singbox", baseURL, subURL),
		"shadowrocket_url": fmt.Sprintf("%s/api/v1/client/subscribe?token=%s&type=shadowrocket", baseURL, subURL),
	}

	// 备用域名（同一 token、同一后端）：主地址打不开的地区，客户端可逐个尝试备用地址，
	// 不必换 token、不必找客服。列表由 subscription_domain + subscription_backup_domains 决定。
	if len(bases) > 1 {
		clashURLs := make([]string, 0, len(bases))
		universalURLs := make([]string, 0, len(bases))
		for _, b := range bases {
			clashURLs = append(clashURLs, fmt.Sprintf("%s/api/v1/client/subscribe?token=%s&type=clash", b, subURL))
			universalURLs = append(universalURLs, fmt.Sprintf("%s/api/v1/client/subscribe?token=%s", b, subURL))
		}
		h["subscribe_urls"] = clashURLs
		h["universal_urls"] = universalURLs
	}
	return h
}

// toString 安全地把 interface{} 转成字符串（gin.H 取出的值可能是 string）
func toString(v interface{}) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func getCurrentAdminUsername(c *gin.Context) *string {
	if user, ok := middleware.GetCurrentUser(c); ok && user != nil {
		return &user.Username
	}
	return nil
}

// asyncSubscriptionLog 异步记录订阅日志，带超时控制
func asyncSubscriptionLog(
	subID, userID uint,
	actionType, actionBy string,
	actionByUserID *uint,
	clientIP string,
	beforeData, afterData map[string]interface{},
	reason string,
) {
	payload := queue.SubscriptionLogPayload{
		SubID:          subID,
		UserID:         userID,
		ActionType:     actionType,
		ActionBy:       actionBy,
		ActionByUserID: actionByUserID,
		ClientIP:       clientIP,
		BeforeData:     beforeData,
		AfterData:      afterData,
		Reason:         reason,
	}

	// 优先走任务队列（异步 + 失败重试）；Redis 不可用/入队失败时 fallback 到 goroutine
	if queue.IsReady() {
		if err := queue.Enqueue(context.Background(), queue.TypeSubscriptionLog, payload); err == nil {
			return
		} else {
			log.Printf("订阅日志入队失败，fallback 到 goroutine: %v", err)
		}
	}

	go func() {
		// 用 Background 而不是请求 ctx：handler 返回后请求 ctx 立即取消，
		// 那样这条日志必然写失败（此前这里既用请求 ctx 建超时、又没把 ctx 传给 DB）。
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if err := utils.CreateSubscriptionLogWithContext(ctx, subID, userID, actionType, actionBy, actionByUserID, clientIP, beforeData, afterData, reason); err != nil {
			// 只记录错误，不阻塞主流程
			select {
			case <-ctx.Done():
				// 超时或被取消，不记录日志
			default:
				log.Printf("failed to create subscription log: %v", err)
			}
		}
	}()
}

// ==========================================
// 核心逻辑函数
// ==========================================

// markSubscriptionFetchAsync 记录「这个用户来拉订阅了」——第三方客户端唯一可靠的活跃信号。
//
// 为什么非阻塞：拉订阅是最高频的路径（客户端按 Profile-Update-Interval 回拉，默认 60 分钟），
// 这里只写 Redis（微秒级）+ 节流落库，必须在后台协程里做，绝不能拖慢配置生成与返回。
func markSubscriptionFetchAsync(userID uint, ua, ip, format string) {
	if userID == 0 {
		return
	}
	go func() {
		software := ""
		if dm := device.NewDeviceManager(); dm != nil {
			software = dm.ParseUserAgent(ua).SoftwareName
		}
		activity.MarkSubscriptionFetch(userID, ua, ip, format, software)
	}()
}

func formatDeviceList(devices []models.Device) []gin.H {
	list := make([]gin.H, 0, len(devices))
	// 列表查询不查询 GeoIP，提升性能
	// geoEnabled := geoip.IsEnabled()
	now := utils.GetBeijingTime()

	for _, d := range devices {
		lastSeen := utils.FormatBeijingLayout(d.LastAccess, TimeLayout)
		if d.LastSeen != nil {
			lastSeen = utils.FormatBeijingLayout(*d.LastSeen, TimeLayout)
		}
		ipAddress := utils.FormatIP(utils.GetStringValue(d.IPAddress))
		// 使用数据库中已存储的位置信息，避免实时查询 GeoIP
		location := utils.FormatLocation(utils.GetStringValue(d.Location))

		// 设备活跃判定：设备没有独立心跳，只能按「最近一次拉订阅时间」分三档
		// （活跃 ≤1h / 近期用过 ≤24h / 离线 >24h，见 services/device.ActivityOf）。
		// 历史缺陷：这里原来只有 online = 「24 小时内有活动」一个布尔值，
		// 于是 20 小时前拉过一次的设备也被标成「在线」，用户根本分不清哪台还在用。
		// 不能直接拿 is_active：该字段只增不减（注册后保持 true），会把不活跃设备永远显示为在线。
		act := device.ActivityOf(d, now)
		online := act.State == device.StateActiveDevice

		list = append(list, gin.H{
			"id":                 d.ID,
			"device_name":        utils.GetStringValue(d.DeviceName),
			"name":               utils.GetStringValue(d.DeviceName),
			"device_fingerprint": d.DeviceFingerprint,
			"device_type":        utils.GetStringValue(d.DeviceType),
			"type":               utils.GetStringValue(d.DeviceType),
			"ip_address":         ipAddress,
			"ip":                 ipAddress,
			"location":           location,
			"os_name":            utils.GetStringValue(d.OSName),
			"os_version":         utils.GetStringValue(d.OSVersion),
			"last_access":        utils.FormatBeijingLayout(d.LastAccess, TimeLayout),
			"last_seen":          lastSeen,
			"created_at":         utils.FormatBeijingLayout(d.CreatedAt, TimeLayout),
			"is_active":          d.IsActive,
			"is_allowed":         d.IsAllowed,
			"online":             online,
			// 设备活跃状态（前端据此渲染标签 + 「X 分钟前」）
			"activity_state":            act.State,
			"activity_state_label":      act.StateLabel,
			"activity_ago_seconds":      act.AgoSeconds,
			"activity_avg_interval_sec": act.AvgIntervalSec,
			"activity_threshold_sec":    act.ThresholdSec,
			"activity_basis":            act.Basis,
			"user_agent":                utils.GetStringValue(d.UserAgent),
			"software_name":             utils.GetStringValue(d.SoftwareName),
			"software_version":          utils.GetStringValue(d.SoftwareVersion),
			"device_model":              utils.GetStringValue(d.DeviceModel),
			"device_brand":              utils.GetStringValue(d.DeviceBrand),
			// 硬件指纹哈希（客户端上报 X-MF-Device-Fp）：客户端用它精确标出
			// 「本机」——同型号两台电脑的 device_model/brand 完全相同，
			// 只靠机型会把别人的机器误标成本机（删本机的引导流程就会走错）。
			"device_hw_fp": utils.GetStringValue(d.DeviceHwFp),
			"access_count": d.AccessCount,
			"remark":       utils.GetStringValue(d.Remark),
		})
	}
	return list
}

func getSubscriptionByID(db *gorm.DB, id string, userID uint) (*models.Subscription, error) {
	var sub models.Subscription
	// userID 必须参与过滤，防止 IDOR
	if err := db.Where("id = ? AND user_id = ?", id, userID).Preload("User").First(&sub).Error; err != nil {
		return nil, err
	}
	return &sub, nil
}

// getSubscriptionByIDAdmin 管理端专用，不限制 userID
func getSubscriptionByIDAdmin(db *gorm.DB, id string) (*models.Subscription, error) {
	var sub models.Subscription
	if err := db.Where("id = ?", id).Preload("User").First(&sub).Error; err != nil {
		return nil, err
	}
	return &sub, nil
}

func performSubscriptionReset(db *gorm.DB, sub *models.Subscription, resetType, reason string, resetBy *string, resetByUserID *uint, ipAddress string) error {
	oldURL := sub.SubscriptionURL
	deviceCountBefore, _ := device.CountActiveDevices(db, sub.ID)

	newURL := utils.GenerateSubscriptionURL()

	// 整体包在事务内：URL 轮换 + 设备删除必须原子完成，
	// 否则设备删除失败时 URL 已轮换但接口报错，用户侧状态不一致
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.Subscription{}).Where("id = ?", sub.ID).
			Updates(map[string]interface{}{
				"subscription_url": newURL,
				"current_devices":  0,
			}).Error; err != nil {
			return err
		}
		sub.SubscriptionURL = newURL
		sub.CurrentDevices = 0

		reset := models.SubscriptionReset{
			UserID:             sub.UserID,
			SubscriptionID:     sub.ID,
			ResetType:          resetType,
			Reason:             reason,
			OldSubscriptionURL: &oldURL,
			NewSubscriptionURL: &newURL,
			DeviceCountBefore:  int(deviceCountBefore),
			DeviceCountAfter:   0,
			ResetBy:            resetBy,
		}
		if err := tx.Create(&reset).Error; err != nil {
			return err
		}

		if err := tx.Where("subscription_id = ?", sub.ID).Delete(&models.Device{}).Error; err != nil {
			return err
		}

		// 事务提交后再清理旧 token 配置缓存
		clearSubConfigCacheAsync(oldURL)

		// 记录日志
		beforeData := map[string]interface{}{
			"subscription_url": oldURL,
			"device_count":     deviceCountBefore,
		}
		afterData := map[string]interface{}{
			"subscription_url": newURL,
			"device_count":     0,
		}
		actionBy := "user"
		var actionByUserID *uint
		if resetBy != nil && resetByUserID != nil {
			// 管理员重置
			actionBy = "admin"
			actionByUserID = resetByUserID
		} else if resetBy != nil {
			// 用户自己重置（通过用户名）
			actionBy = "user"
			actionByUserID = &sub.UserID
		} else {
			// 系统重置
			actionBy = "system"
		}

		// 使用传入的 IP 地址记录日志
		asyncSubscriptionLog(sub.ID, sub.UserID, "reset", actionBy, actionByUserID, ipAddress, beforeData, afterData, reason)

		return nil
	})
}

// calculateSubscriptionValue 计算订阅剩余价值
func calculateSubscriptionValue(db *gorm.DB, sub models.Subscription, userID uint) (float64, int, float64, int, float64) {
	now := utils.GetBeijingTime()
	days, _ := utils.RemainingDays(sub.ExpireTime, now)

	var originalPkgPrice float64 = 0
	var originalPkgDays int = 0

	// 1. 尝试从关联套餐获取
	if sub.PackageID != nil {
		var pkg models.Package
		if err := db.First(&pkg, *sub.PackageID).Error; err == nil {
			originalPkgPrice = pkg.Price
			originalPkgDays = pkg.DurationDays
		}
	}

	// 2. 尝试从最近订单或推断
	if originalPkgDays <= 0 {
		totalDuration := int(sub.ExpireTime.Sub(sub.CreatedAt).Hours() / 24)
		if totalDuration <= 0 {
			totalDuration = 30
		}

		// 尝试查找最近的支付订单
		var recentOrder models.Order
		if err := db.Where("user_id = ? AND status = ?", userID, "paid").Order("created_at DESC").First(&recentOrder).Error; err == nil {
			var pkg models.Package
			if err := db.First(&pkg, recentOrder.PackageID).Error; err == nil {
				originalPkgPrice = recentOrder.Amount
				originalPkgDays = pkg.DurationDays
			}
		}

		// 尝试匹配相似时长的套餐
		if originalPkgDays <= 0 {
			var similarPkg models.Package
			if err := db.Where("duration_days BETWEEN ? AND ? AND is_active = ?", totalDuration-5, totalDuration+5, true).
				Order(fmt.Sprintf("ABS(duration_days - %d) ASC", totalDuration)).
				First(&similarPkg).Error; err == nil {
				originalPkgPrice = similarPkg.Price
				originalPkgDays = similarPkg.DurationDays
			}
		}

		// 兜底策略
		if originalPkgDays <= 0 {
			originalPkgDays = totalDuration
			if originalPkgDays <= 0 {
				originalPkgDays = 30
			}
			originalPkgPrice = float64(originalPkgDays) * 1.0 // 默认一天一元
		}
	}

	dailyPrice := originalPkgPrice / float64(originalPkgDays)
	convertedAmount := float64(days) * dailyPrice
	convertedAmount = math.Round(convertedAmount*100) / 100 // 保留两位小数

	return convertedAmount, days, dailyPrice, originalPkgDays, originalPkgPrice
}

// ==========================================
// Handlers
// ==========================================

func GetSubscriptions(c *gin.Context) {
	user, ok := getCurrentUserOrError(c)
	if !ok {
		return
	}
	var subscriptions []models.Subscription
	db := database.GetDB()
	// 预加载用户信息，避免N+1查询
	if err := db.Preload("User").Where("user_id = ?", user.ID).Find(&subscriptions).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "获取订阅列表失败", err)
		return
	}
	utils.SuccessResponse(c, http.StatusOK, "", subscriptions)
}

func GetSubscription(c *gin.Context) {
	user, ok := getCurrentUserOrError(c)
	if !ok {
		return
	}
	sub, ok := fetchSubscription(c, database.GetDB(), c.Param("id"), user.ID)
	if !ok {
		return
	}
	utils.SuccessResponse(c, http.StatusOK, "", sub)
}

func CreateSubscription(c *gin.Context) {
	user, ok := getCurrentUserOrError(c)
	if !ok {
		return
	}
	// 安全修复：该接口原先允许任意用户自助创建（无唯一/频率限制），可无限刷
	// "默认 X 设备 / Y 个月" 的免费订阅。订阅应由下单/管理员发放，这里限制为管理员专用。
	if !user.IsAdmin {
		utils.ErrorResponse(c, http.StatusForbidden, "订阅由购买套餐或管理员发放，不能自助创建", nil)
		return
	}
	db := database.GetDB()
	// 已有有效订阅时拒绝重复创建
	var existing int64
	if err := db.Model(&models.Subscription{}).
		Where("user_id = ? AND status = ? AND expire_time > ?", user.ID, utils.SubscriptionStatusActive, utils.GetBeijingTime()).
		Count(&existing).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "检查订阅失败", err)
		return
	}
	if existing > 0 {
		utils.ErrorResponse(c, http.StatusBadRequest, "该用户已有有效订阅，请勿重复创建", nil)
		return
	}
	deviceLimit, durationMonths := getDefaultSubscriptionSettings(db)

	now := utils.GetBeijingTime()
	var expireTime time.Time
	if durationMonths <= 0 {
		expireTime = time.Date(now.Year(), now.Month(), now.Day(), 23, 59, 59, 0, now.Location())
	} else {
		expireTime = now.AddDate(0, durationMonths, 0)
	}

	sub := models.Subscription{
		UserID:          user.ID,
		SubscriptionURL: utils.GenerateSubscriptionURL(),
		DeviceLimit:     deviceLimit,
		CurrentDevices:  0,
		IsActive:        true,
		Status:          utils.SubscriptionStatusActive,
		ExpireTime:      expireTime,
	}
	if err := db.Create(&sub).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "创建订阅失败", err)
		return
	}

	// 记录日志
	afterData := map[string]interface{}{
		"subscription_id": sub.ID,
		"device_limit":    sub.DeviceLimit,
		"expire_time":     utils.FormatBeijingLayout(sub.ExpireTime, TimeLayout),
		"status":          sub.Status,
	}
	asyncSubscriptionLog(sub.ID, user.ID, "create", "user", &user.ID, utils.GetRealClientIP(c), nil, afterData, "用户创建订阅")

	utils.SuccessResponse(c, http.StatusCreated, "", sub)
}

func GetAdminSubscriptions(c *gin.Context) {
	db := database.GetDB()
	query := db.Model(&models.Subscription{})
	p := utils.ParsePagination(c)
	page, size := p.Page, p.Size

	// 精确按用户过滤：仪表盘「实时动态」点某个用户时带 user_id 过来。
	// 有 user_id 时以它为准（不再走模糊搜索）——否则用户名模糊匹配可能命中
	// 别人的备注/邮箱，看起来就像「点了 A 却出现 B」。
	if uidStr := c.Query("user_id"); uidStr != "" {
		uid, err := strconv.Atoi(uidStr)
		if err != nil || uid <= 0 {
			utils.ErrorResponse(c, http.StatusBadRequest, "user_id 参数无效", nil)
			return
		}
		query = query.Where("subscriptions.user_id = ?", uid)
	} else if keyword := utils.SanitizeSearchKeyword(c.DefaultQuery("search", c.Query("keyword"))); keyword != "" {
		likeKey := "%" + keyword + "%"
		// 用子查询匹配用户，避免 JOIN 影响 Count 和 Preload
		userSubQuery := db.Model(&models.User{}).Select("id").Where("username LIKE ? OR email LIKE ? OR notes LIKE ?", likeKey, likeKey, likeKey)
		resetSubQuery := db.Model(&models.SubscriptionReset{}).Select("DISTINCT user_id").Where("old_subscription_url LIKE ?", likeKey)
		// 支持按「订阅 ID」或「客户 ID」精确搜索（纯数字时）
		if id, err := strconv.ParseUint(strings.TrimSpace(keyword), 10, 64); err == nil {
			query = query.Where(
				"subscriptions.subscription_url LIKE ? OR subscriptions.user_id IN (?) OR subscriptions.user_id IN (?) OR subscriptions.id = ? OR subscriptions.user_id = ?",
				likeKey, userSubQuery, resetSubQuery, id, id)
		} else {
			query = query.Where(
				"subscriptions.subscription_url LIKE ? OR subscriptions.user_id IN (?) OR subscriptions.user_id IN (?)",
				likeKey, userSubQuery, resetSubQuery)
		}
	}

	if status := c.Query("status"); status != "" {
		switch status {
		case "active":
			query = query.Where("status = ? AND is_active = ?", "active", true)
		case "expired":
			query = query.Where("expire_time < ?", utils.GetBeijingTime())
		case "inactive":
			query = query.Where("is_active = ?", false)
		}
	}

	if lineType := c.Query("line_type"); lineType != "" {
		customNodeUserSubQuery := db.Model(&models.UserCustomNode{}).Select("DISTINCT user_id")
		switch lineType {
		case "normal":
			query = query.Where("subscriptions.user_id NOT IN (?) OR subscriptions.user_id IN (?)",
				customNodeUserSubQuery,
				db.Model(&models.User{}).Select("id").Where("special_node_subscription_type = ? OR special_node_subscription_type = ?", "normal", ""))
		case "special_only":
			query = query.
				Where("subscriptions.user_id IN (?)", customNodeUserSubQuery).
				Where("subscriptions.user_id IN (?)", db.Model(&models.User{}).Select("id").Where("special_node_subscription_type = ?", "special_only"))
		case "special_with_normal":
			query = query.
				Where("subscriptions.user_id IN (?)", customNodeUserSubQuery).
				Where("subscriptions.user_id IN (?)", db.Model(&models.User{}).Select("id").Where("special_node_subscription_type = ?", "both"))
		}
	}

	var total int64
	total, _ = utils.CachedCount("subscriptions|"+c.Request.URL.RawQuery, 15*time.Second, func() (int64, error) {
		var n int64
		err := query.Session(&gorm.Session{}).Count(&n).Error
		return n, err
	})

	sort := c.DefaultQuery("sort", "add_time_desc")
	needOnlineJoin := sort == "online_devices_desc" || sort == "online_devices_asc"
	if needOnlineJoin {
		// is_active 传布尔参数，兼容 SQLite/MySQL/PostgreSQL
		query = query.Joins("LEFT JOIN (SELECT subscription_id, COUNT(*) as online_count FROM devices WHERE is_active = ? GROUP BY subscription_id) AS od ON od.subscription_id = subscriptions.id", true)
	}

	sortMap := map[string]string{
		"add_time_desc":       "subscriptions.created_at DESC",
		"add_time_asc":        "subscriptions.created_at ASC",
		"expire_time_desc":    "expire_time DESC",
		"expire_time_asc":     "expire_time ASC",
		"device_count_desc":   "current_devices DESC",
		"device_count_asc":    "current_devices ASC",
		"device_limit_desc":   "device_limit DESC",
		"device_limit_asc":    "device_limit ASC",
		"apple_count_desc":    "universal_count DESC",
		"apple_count_asc":     "universal_count ASC",
		"clash_count_desc":    "clash_count DESC",
		"clash_count_asc":     "clash_count ASC",
		"online_devices_desc": "COALESCE(od.online_count, 0) DESC",
		"online_devices_asc":  "COALESCE(od.online_count, 0) ASC",
	}

	if order, ok := sortMap[sort]; ok {
		query = query.Order(order)
	} else {
		query = query.Order("subscriptions.created_at DESC")
	}

	var subscriptions []models.Subscription
	if err := query.Preload("User").Preload("Package").Offset((page - 1) * size).Limit(size).Find(&subscriptions).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "获取订阅列表失败", err)
		return
	}

	list := buildSubscriptionListData(db, subscriptions, c)
	utils.SuccessResponse(c, http.StatusOK, "", utils.PaginatedList(list, "subscriptions", total, page, size))
}

func buildSubscriptionListData(db *gorm.DB, subscriptions []models.Subscription, c *gin.Context) []gin.H {
	// 搜索词（数字时用于区分：命中订阅ID / 客户ID / 仅关键词）
	adminSearchKeyword := strings.TrimSpace(c.DefaultQuery("search", c.Query("keyword")))
	adminSearchID := uint(0)
	if adminSearchKeyword != "" {
		if id, err := strconv.ParseUint(adminSearchKeyword, 10, 64); err == nil {
			adminSearchID = uint(id)
		}
	}
	if len(subscriptions) == 0 {
		return []gin.H{}
	}

	subIDs := make([]uint, len(subscriptions))
	userIDs := make([]uint, 0, len(subscriptions))
	userIDSet := make(map[uint]bool)
	for i, s := range subscriptions {
		subIDs[i] = s.ID
		if !userIDSet[s.UserID] {
			userIDs = append(userIDs, s.UserID)
			userIDSet[s.UserID] = true
		}
	}

	var users []models.User
	userMap := make(map[uint]*models.User)
	if len(userIDs) > 0 {
		db.Where("id IN ?", userIDs).Find(&users)
		for i := range users {
			userMap[users[i].ID] = &users[i]
		}
	}

	var customNodeCounts []struct {
		UserID          uint
		CustomNodeCount int64
	}
	if len(userIDs) > 0 {
		db.Model(&models.UserCustomNode{}).
			Select("user_id, COUNT(*) as custom_node_count").
			Where("user_id IN ?", userIDs).
			Group("user_id").
			Scan(&customNodeCounts)
	}
	customNodeCountMap := make(map[uint]int64)
	for _, cc := range customNodeCounts {
		customNodeCountMap[cc.UserID] = cc.CustomNodeCount
	}

	// 优化：一次性查询统计信息
	type Stat struct {
		SubID uint
		Type  *string
		Count int64
	}
	var onlineStats, typeStats []Stat

	db.Model(&models.Device{}).Select("subscription_id as sub_id, count(*) as count").
		Where("subscription_id IN ? AND is_active = ?", subIDs, true).
		Group("subscription_id").Scan(&onlineStats)

	db.Model(&models.Device{}).Select("subscription_id as sub_id, subscription_type as type, count(*) as count").
		Where("subscription_id IN ?", subIDs).
		Group("subscription_id, subscription_type").Scan(&typeStats)

	onlineMap := make(map[uint]int64)
	appleMap := make(map[uint]int64)
	clashMap := make(map[uint]int64)

	for _, s := range onlineStats {
		onlineMap[s.SubID] = s.Count
	}
	for _, s := range typeStats {
		if s.Type == nil {
			continue
		}
		if *s.Type == "v2ray" || *s.Type == "ssr" {
			appleMap[s.SubID] += s.Count
		} else if *s.Type == "clash" {
			clashMap[s.SubID] += s.Count
		}
	}

	now := utils.GetBeijingTime()
	list := make([]gin.H, 0, len(subscriptions))
	// 订阅域名只解析一次，避免每行都查 system_configs
	baseURL := utils.SubscriptionBaseURL(c.Request, database.GetDB())
	baseURLs := utils.SubscriptionBaseURLs(c.Request, database.GetDB())

	for _, sub := range subscriptions {
		online := onlineMap[sub.ID]
		curr := sub.CurrentDevices
		if curr < int(online) {
			curr = int(online)
		}

		universal, clash := subscriptionURLsFromBase(baseURL, sub.SubscriptionURL)

		var userInfo gin.H
		var userNotes string
		if sub.User.ID > 0 {
			if sub.User.Notes.Valid {
				userNotes = sub.User.Notes.String
			}
			customNodeCount := customNodeCountMap[sub.User.ID]
			userInfo = gin.H{"id": sub.User.ID, "username": sub.User.Username, "email": sub.User.Email, "notes": userNotes, "custom_node_count": customNodeCount, "is_special_node_user": customNodeCount > 0, "special_node_subscription_type": sub.User.SpecialNodeSubscriptionType}
		} else if user, ok := userMap[sub.UserID]; ok {
			if user.Notes.Valid {
				userNotes = user.Notes.String
			}
			customNodeCount := customNodeCountMap[user.ID]
			userInfo = gin.H{"id": user.ID, "username": user.Username, "email": user.Email, "notes": userNotes, "custom_node_count": customNodeCount, "is_special_node_user": customNodeCount > 0, "special_node_subscription_type": user.SpecialNodeSubscriptionType}
		} else {
			userInfo = gin.H{
				"id":       0,
				"username": fmt.Sprintf("用户已删除 (ID: %d)", sub.UserID),
				"email":    fmt.Sprintf("deleted_user_%d", sub.UserID),
				"deleted":  true,
			}
		}

		daysUntil, isExpired := 0, false
		if !sub.ExpireTime.IsZero() {
			daysUntil, isExpired = utils.RemainingDays(sub.ExpireTime, now)
		}

		universalCount := sub.UniversalCount
		if universalCount == 0 && appleMap[sub.ID] > 0 {
			universalCount = int(appleMap[sub.ID])
		}
		clashCount := sub.ClashCount
		if clashCount == 0 && clashMap[sub.ID] > 0 {
			clashCount = int(clashMap[sub.ID])
		}

		// 匹配来源标注：数字搜索时区分「订阅ID / 客户ID / 关键词」，避免两个客户分不清
		matchType := ""
		if adminSearchKeyword != "" {
			subIDHit := adminSearchID != 0 && sub.ID == adminSearchID
			uidHit := adminSearchID != 0 && sub.UserID == adminSearchID
			kwLower := strings.ToLower(adminSearchKeyword)
			emailStr, _ := userInfo["email"].(string)
			nameStr, _ := userInfo["username"].(string)
			keywordHit := strings.Contains(strings.ToLower(emailStr), kwLower) ||
				strings.Contains(strings.ToLower(nameStr), kwLower) ||
				strings.Contains(strings.ToLower(sub.SubscriptionURL), kwLower)
			switch {
			case subIDHit && uidHit:
				matchType = "both"
			case subIDHit:
				matchType = "subscription_id"
			case uidHit:
				matchType = "user_id"
			case keywordHit:
				matchType = "keyword"
			}
		}
		list = append(list, gin.H{
			"id":               sub.ID,
			"user_id":          sub.UserID,
			"match_type":       matchType,
			"user":             userInfo,
			"username":         userInfo["username"],
			"email":            userInfo["email"],
			"subscription_url": sub.SubscriptionURL,
			"universal_url":    universal,
			"clash_url":        clash,
			// 备用订阅域名（主地址打不开的地区可用）：前端展示、客户端可逐一尝试
			"subscribe_urls":    clashURLsFromBases(baseURLs, sub.SubscriptionURL),
			"status":            sub.Status,
			"is_active":         sub.IsActive,
			"device_limit":      sub.DeviceLimit,
			"current_devices":   curr,
			"online_devices":    online,
			"apple_count":       universalCount,
			"clash_count":       clashCount,
			"expire_time":       utils.FormatBeijingLayout(sub.ExpireTime, TimeLayout),
			"days_until_expire": daysUntil,
			"is_expired":        isExpired,
			"created_at":        utils.FormatBeijingLayout(sub.CreatedAt, TimeLayout),
		})
	}

	return list
}

func GetUserSubscriptionDevices(c *gin.Context) {
	user, ok := getCurrentUserOrError(c)
	if !ok {
		return
	}
	db := database.GetDB()
	var sub models.Subscription
	if err := db.Where("user_id = ?", user.ID).Order("created_at DESC").First(&sub).Error; err != nil {
		// 没有订阅时也要保持**同一响应结构**：此前提前 return `[]`，客户端
		// （MoneyFly / 网页）拿不到 allow_delete_device 字段 → 只能按"不可删除"兜底，
		// 管理员打开开关后这类用户仍看不到删除入口，看起来像"开关没生效"。
		utils.SuccessResponse(c, http.StatusOK, "", gin.H{
			"devices":             []gin.H{},
			"total":               0,
			"allow_delete_device": UserDeviceDeleteAllowed(db),
		})
		return
	}

	// 状态筛选 / 统计 / 排序全部用**同一套 Go 判定**（services/device.ActivityOf）。
	//
	// 为什么不用 SQL 过滤：原先这里用 SQL 的 COALESCE(last_seen,last_access) 比较时间做筛选与统计，
	// 实测出现了自相矛盾的结果 —— 逐台判定显示某台「活跃」，按 state=active 筛选却查不到它，
	// 根因是 SQL 的时间比较依赖数据库里时间字符串的具体格式（写入方/时区/精度稍有差异就比错）。
	// 设备数受设备数上限约束（通常个位数到几十），全量取出后在内存里判定最稳，
	// 也就不会再出现「列表显示活跃、筛选说离线」这种让用户不信任的问题。
	stateFilter := strings.TrimSpace(c.Query("state"))
	now := utils.GetBeijingTime()

	var allDevices []models.Device
	if err := db.Where("subscription_id = ? AND is_active = ?", sub.ID, true).
		Find(&allDevices).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "获取设备列表失败", err)
		return
	}

	counts := device.CountByActivity(allDevices, now)

	filtered := make([]models.Device, 0, len(allDevices))
	for _, d := range allDevices {
		if stateFilter != "" && device.ActivityOf(d, now).State != stateFilter {
			continue
		}
		filtered = append(filtered, d)
	}
	// 最近活跃的排前面
	sort.SliceStable(filtered, func(i, j int) bool {
		return device.LastActiveAt(filtered[i]).After(device.LastActiveAt(filtered[j]))
	})

	page, size, offset := getPagination(c)
	total := int64(len(filtered))
	if offset > len(filtered) {
		offset = len(filtered)
	}
	endIdx := offset + size
	if endIdx > len(filtered) {
		endIdx = len(filtered)
	}
	devices := filtered[offset:endIdx]

	// 机型统计：全部在册设备，与分页/状态筛选无关
	var totalMobile, totalDesktop int64
	for _, d := range allDevices {
		switch utils.GetStringValue(d.DeviceType) {
		case "mobile":
			totalMobile++
		case "desktop":
			totalDesktop++
		}
	}

	utils.SuccessResponse(c, http.StatusOK, "", gin.H{
		"devices": formatDeviceList(devices),
		"total":   total,
		"page":    page,
		"size":    size,
		// total_online 是历史字段（24 小时内有拉取），保留兼容；
		// 三档口径给设备管理页展示真实状态：活跃（1 小时内）/ 近期用过（1~24 小时）/ 离线（>24 小时）
		"total_online":  counts.Active + counts.Recent,
		"total_active":  counts.Active,
		"total_recent":  counts.Recent,
		"total_offline": counts.Offline,
		// 判定窗口参数（前端据此渲染文案，避免写死后与后端漂移）
		"activity_windows": device.Windows(),
		"total_mobile":     totalMobile,
		"total_desktop":    totalDesktop,
		// 是否允许用户删除设备（系统设置 → 用户与注册）。
		// 与 /settings/public-settings 里有同一开关，但那个接口前端缓存 1 小时，
		// 管理端一改就要等缓存过期；这里随设备列表实时下发，页面始终按最新值渲染。
		"allow_delete_device": UserDeviceDeleteAllowed(database.GetDB()),
	})
}
func GetSubscriptionDevices(c *gin.Context) {
	sub, ok := fetchSubscriptionAdmin(c, database.GetDB(), c.Param("id"))
	if !ok {
		return
	}
	var devices []models.Device
	// 仅活跃设备（被踢下线/停用的软删行不在列表展示）
	database.GetDB().Where("subscription_id = ? AND is_active = ?", sub.ID, true).Find(&devices)
	utils.SuccessResponse(c, http.StatusOK, "", gin.H{
		"devices":         formatDeviceList(devices),
		"device_limit":    sub.DeviceLimit,
		"current_devices": sub.CurrentDevices,
	})
}

func BatchClearDevices(c *gin.Context) {
	var req struct {
		SubscriptionIDs []uint `json:"subscription_ids" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "参数错误", err)
		return
	}
	if len(req.SubscriptionIDs) == 0 {
		utils.SuccessResponse(c, http.StatusOK, "未选择订阅", nil)
		return
	}
	db := database.GetDB()
	var subs []models.Subscription
	if err := db.Select("subscription_url").Where("id IN ?", req.SubscriptionIDs).Find(&subs).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "查询订阅失败", err)
		return
	}
	// 删设备与清零计数必须同事务：中途失败会留下「设备已删、计数还是旧值」，
	// 用户侧看到"已用 5/3 台"却查不到任何设备。
	tx := db.Begin()
	if tx.Error != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "系统繁忙，请稍后重试", tx.Error)
		return
	}
	if err := tx.Where("subscription_id IN ?", req.SubscriptionIDs).Delete(&models.Device{}).Error; err != nil {
		tx.Rollback()
		utils.ErrorResponse(c, http.StatusInternalServerError, "清除设备失败", err)
		return
	}
	if err := tx.Model(&models.Subscription{}).Where("id IN ?", req.SubscriptionIDs).Update("current_devices", 0).Error; err != nil {
		tx.Rollback()
		utils.ErrorResponse(c, http.StatusInternalServerError, "重置设备计数失败", err)
		return
	}
	if err := tx.Commit().Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "保存失败", err)
		return
	}
	clearSubConfigCachesAsync(subscriptionURLs(subs))
	utils.CreateAuditLog(c, "batch_clear_devices", "subscription", 0,
		fmt.Sprintf("管理员批量清除 %d 个订阅的设备", len(req.SubscriptionIDs)),
		map[string]interface{}{"subscription_ids": req.SubscriptionIDs, "count": len(req.SubscriptionIDs)},
		map[string]interface{}{"cleared": len(req.SubscriptionIDs), "current_devices": 0})
	utils.SuccessResponse(c, http.StatusOK, "设备已清除", nil)
}

func UpdateSubscription(c *gin.Context) {
	var req struct {
		DeviceLimit *int    `json:"device_limit"`
		ExpireTime  *string `json:"expire_time"`
		IsActive    *bool   `json:"is_active"`
		Status      string  `json:"status"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "参数错误", err)
		return
	}

	db := database.GetDB()
	sub, ok := fetchSubscriptionAdmin(c, db, c.Param("id"))
	if !ok {
		return
	}

	// 获取操作用户信息
	targetUsername := ""
	targetEmail := ""
	if sub.User.ID > 0 {
		targetUsername = sub.User.Username
		targetEmail = sub.User.Email
	}

	// 记录变更前数据
	beforeData := map[string]interface{}{
		"device_limit":    sub.DeviceLimit,
		"is_active":       sub.IsActive,
		"status":          sub.Status,
		"expire_time":     utils.FormatBeijingLayout(sub.ExpireTime, TimeLayout),
		"target_user_id":  sub.UserID,
		"target_username": targetUsername,
		"target_email":    targetEmail,
	}

	if req.DeviceLimit != nil {
		sub.DeviceLimit = *req.DeviceLimit
	}
	if req.IsActive != nil {
		sub.IsActive = *req.IsActive
	}
	if req.Status != "" {
		sub.Status = req.Status
	}
	if req.ExpireTime != nil && *req.ExpireTime != "" {
		if t, err := utils.ParseBeijingLayout(DateFormat, *req.ExpireTime); err == nil {
			sub.ExpireTime = t
		} else if t, err := utils.ParseBeijingLayout(TimeLayout, *req.ExpireTime); err == nil {
			sub.ExpireTime = t
		}
	}
	if err := db.Save(sub).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "更新失败", err)
		return
	}

	// 根据实际变更内容决定操作类型
	actionType := "update"
	auditActionType := "update_subscription"
	if req.IsActive != nil {
		if *req.IsActive {
			auditActionType = "activate_subscription"
		} else {
			auditActionType = "deactivate_subscription"
		}
	} else if req.DeviceLimit != nil && (req.ExpireTime == nil || *req.ExpireTime == "") {
		auditActionType = "update_device_limit"
	} else if req.ExpireTime != nil && *req.ExpireTime != "" && req.DeviceLimit == nil {
		auditActionType = "update_expire_time"
	}
	actionBy := "user"
	var actionByUserID *uint
	currentUser, ok := middleware.GetCurrentUser(c)
	if ok && currentUser != nil {
		if currentUser.IsAdmin {
			actionBy = "admin"
			actionByUserID = &currentUser.ID
		} else {
			actionBy = "user"
			actionByUserID = &currentUser.ID
		}
	}
	afterData := map[string]interface{}{
		"device_limit":    sub.DeviceLimit,
		"is_active":       sub.IsActive,
		"status":          sub.Status,
		"expire_time":     utils.FormatBeijingLayout(sub.ExpireTime, TimeLayout),
		"target_user_id":  sub.UserID,
		"target_username": targetUsername,
		"target_email":    targetEmail,
	}

	asyncSubscriptionLog(sub.ID, sub.UserID, actionType, actionBy, actionByUserID, utils.GetRealClientIP(c), beforeData, afterData, "更新订阅")
	if actionBy == "admin" {
		changes := []string{}
		if req.DeviceLimit != nil {
			changes = append(changes, fmt.Sprintf("设备数 %d→%d", beforeData["device_limit"], sub.DeviceLimit))
		}
		if req.ExpireTime != nil && *req.ExpireTime != "" {
			changes = append(changes, fmt.Sprintf("到期时间 %s→%s", beforeData["expire_time"], utils.FormatBeijingLayout(sub.ExpireTime, TimeLayout)))
		}
		if req.IsActive != nil {
			changes = append(changes, fmt.Sprintf("状态 %v→%v", beforeData["is_active"], sub.IsActive))
		}
		changeDesc := strings.Join(changes, "，")
		if changeDesc == "" {
			changeDesc = "无变更"
		}
		utils.CreateAuditLog(c, auditActionType, "subscription", sub.ID,
			fmt.Sprintf("管理员更新 %s(%s) 订阅: %s", targetUsername, targetEmail, changeDesc),
			beforeData, afterData)
	}
	clearSubConfigCacheAsync(sub.SubscriptionURL)
	utils.SuccessResponse(c, http.StatusOK, "更新成功", nil)
}

func ResetSubscription(c *gin.Context) {
	db := database.GetDB()
	sub, ok := fetchSubscriptionAdmin(c, db, c.Param("id"))
	if !ok {
		return
	}

	ipAddress := utils.GetRealClientIP(c)
	adminUser, _ := middleware.GetCurrentUser(c)
	var adminUserID *uint
	if adminUser != nil {
		adminUserID = &adminUser.ID
	}
	oldURL := sub.SubscriptionURL
	if err := performSubscriptionReset(db, sub, "admin_reset", "管理员重置订阅地址", getCurrentAdminUsername(c), adminUserID, ipAddress); err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "重置失败", err)
		return
	}
	utils.CreateAuditLog(c, "reset_subscription", "subscription", sub.ID,
		fmt.Sprintf("管理员重置用户 %s(ID:%d) 订阅地址", sub.User.Username, sub.User.ID),
		map[string]interface{}{
			"target_user_id":       sub.UserID,
			"target_username":      sub.User.Username,
			"old_subscription_url": oldURL,
		},
		map[string]interface{}{
			"new_subscription_url": sub.SubscriptionURL,
		})
	payload := buildResetEmailPayload(c, *sub)
	go sendResetEmail(payload, sub.User, "管理员重置")
	utils.SuccessResponse(c, http.StatusOK, "订阅已重置", sub)
}

func ExtendSubscription(c *gin.Context) {
	var req struct {
		Days int `json:"days" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "days 必填", err)
		return
	}
	db := database.GetDB()
	sub, ok := fetchSubscriptionAdmin(c, db, c.Param("id"))
	if !ok {
		return
	}

	oldExp := "未设置"
	if !sub.ExpireTime.IsZero() {
		oldExp = utils.FormatBeijingLayout(sub.ExpireTime, TimeLayout)
	} else {
		sub.ExpireTime = utils.GetBeijingTime()
	}
	sub.ExpireTime = sub.ExpireTime.AddDate(0, 0, req.Days)
	db.Save(sub)
	utils.CreateAuditLog(c, "extend_subscription", "subscription", sub.ID,
		fmt.Sprintf("管理员延长用户 %s(ID:%d, 邮箱:%s) 订阅 %d 天，到期时间 %s → %s",
			sub.User.Username, sub.User.ID, sub.User.Email, req.Days, oldExp, utils.FormatBeijingLayout(sub.ExpireTime, TimeLayout)),
		map[string]interface{}{
			"target_user_id":  sub.UserID,
			"target_username": sub.User.Username,
			"target_email":    sub.User.Email,
			"device_limit":    sub.DeviceLimit,
			"extend_days":     req.Days,
			"old_expire_time": oldExp,
			"new_expire_time": utils.FormatBeijingLayout(sub.ExpireTime, TimeLayout),
		},
		map[string]interface{}{
			"expire_time":  utils.FormatBeijingLayout(sub.ExpireTime, TimeLayout),
			"device_limit": sub.DeviceLimit,
		})
	// 异步发送通知（带超时）
	go func(ctx context.Context, userEmail, username string, pkgID *int64, oldExp, newExp, nowStr string) {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()

		pkgName := "默认套餐"
		if pkgID != nil && *pkgID > 0 {
			var pkg models.Package
			if err := db.WithContext(ctx).First(&pkg, uint(*pkgID)).Error; err == nil {
				pkgName = pkg.Name
			}
		}
		if err := email.NewEmailService().QueueEmail(userEmail, "续费成功",
			email.NewEmailTemplateBuilder().GetRenewalConfirmationTemplate(username, pkgName, oldExp, newExp, nowStr, 0), "renewal_confirmation"); err != nil {
			select {
			case <-ctx.Done():
				// 超时，不记录错误
			default:
				log.Printf("failed to queue email: %v", err)
			}
		}
	}(context.Background(), sub.User.Email, sub.User.Username, sub.PackageID, oldExp, utils.FormatBeijingLayout(sub.ExpireTime, TimeLayout), utils.FormatBeijingTime(utils.GetBeijingTime()))
	utils.SuccessResponse(c, http.StatusOK, "订阅已延长", sub)
}

func ResetUserSubscription(c *gin.Context) {
	userID := c.Param("id")
	db := database.GetDB()
	var subs []models.Subscription
	db.Where("user_id = ?", userID).Find(&subs)
	adminName := getCurrentAdminUsername(c)
	adminUser, _ := middleware.GetCurrentUser(c)
	var adminUserID *uint
	if adminUser != nil {
		adminUserID = &adminUser.ID
	}

	ipAddress := utils.GetRealClientIP(c)
	for _, sub := range subs {
		subCopy := sub
		_ = performSubscriptionReset(db, &subCopy, "admin_reset", "管理员重置用户订阅地址", adminName, adminUserID, ipAddress)
	}
	utils.CreateAuditLog(c, "reset_user_subscription", "user", 0,
		fmt.Sprintf("管理员重置用户(ID:%s)全部 %d 个订阅地址", userID, len(subs)),
		map[string]interface{}{
			"target_user_id":     userID,
			"subscription_count": len(subs),
		}, nil)
	utils.SuccessResponse(c, http.StatusOK, "用户订阅已重置", nil)
}

func SendSubscriptionEmail(c *gin.Context) {
	db := database.GetDB()
	var user models.User
	var sub models.Subscription
	if err := db.First(&user, c.Param("id")).Error; err != nil {
		utils.ErrorResponse(c, http.StatusNotFound, "用户不存在", err)
		return
	}
	if err := db.Where("user_id = ?", user.ID).First(&sub).Error; err != nil {
		utils.ErrorResponse(c, http.StatusNotFound, "用户没有订阅", err)
		return
	}
	if err := queueSubEmail(c, sub, user); err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "发送邮件失败", err)
		return
	}
	utils.CreateAuditLog(c, "send_subscription_email", "subscription", sub.ID,
		fmt.Sprintf("管理员向用户 %s(ID:%d, 邮箱:%s) 发送订阅地址邮件", user.Username, user.ID, user.Email),
		map[string]interface{}{
			"target_user_id":   user.ID,
			"target_username":  user.Username,
			"target_email":     user.Email,
			"subscription_url": sub.SubscriptionURL,
		}, nil)
	utils.SuccessResponse(c, http.StatusOK, "订阅邮件已加入队列", nil)
}

func ClearUserDevices(c *gin.Context) {
	userID := c.Param("id")
	db := database.GetDB()
	var subs []models.Subscription
	db.Select("id, subscription_url").Where("user_id = ?", userID).Find(&subs)
	var totalDevices int64
	if len(subs) > 0 {
		var subIDs []uint
		for _, sub := range subs {
			subIDs = append(subIDs, sub.ID)
		}
		db.Model(&models.Device{}).Where("subscription_id IN ?", subIDs).Count(&totalDevices)
		db.Where("subscription_id IN ?", subIDs).Delete(&models.Device{})
		db.Model(&models.Subscription{}).Where("id IN ?", subIDs).Update("current_devices", 0)
		clearSubConfigCachesAsync(subscriptionURLs(subs))
	}
	utils.CreateAuditLog(c, "clear_user_devices", "user", 0,
		fmt.Sprintf("管理员清理用户(ID:%s)全部设备，共 %d 台", userID, totalDevices),
		map[string]interface{}{
			"target_user_id":     userID,
			"subscription_count": len(subs),
			"device_count":       totalDevices,
		}, nil)
	utils.SuccessResponse(c, http.StatusOK, "设备已清理", nil)
}

func ResetUserSubscriptionSelf(c *gin.Context) {
	user, ok := getCurrentUserOrError(c)
	if !ok {
		return
	}
	db := database.GetDB()
	var sub models.Subscription
	if err := db.Where("user_id = ?", user.ID).First(&sub).Error; err != nil {
		utils.ErrorResponse(c, http.StatusNotFound, "订阅不存在", err)
		return
	}

	reason := "用户主动重置订阅地址"
	ipAddress := utils.GetRealClientIP(c)
	userID := user.ID
	if err := performSubscriptionReset(db, &sub, "user_reset", reason, &user.Username, &userID, ipAddress); err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "重置失败", err)
		return
	}

	payload := buildResetEmailPayload(c, sub)
	go sendResetEmail(payload, *user, reason)
	utils.SuccessResponse(c, http.StatusOK, "订阅已重置", sub)
}

func SendSubscriptionEmailSelf(c *gin.Context) {
	user, ok := getCurrentUserOrError(c)
	if !ok {
		return
	}
	var sub models.Subscription
	if err := database.GetDB().Where("user_id = ?", user.ID).First(&sub).Error; err != nil {
		utils.ErrorResponse(c, http.StatusNotFound, "您还没有订阅", err)
		return
	}
	go notification.NewNotificationService().SendAdminNotification("subscription_sent", map[string]interface{}{"username": user.Username, "email": user.Email, "send_time": utils.FormatBeijingTime(utils.GetBeijingTime())})
	if err := queueSubEmail(c, sub, *user); err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "发送邮件失败", err)
		return
	}
	sendCustomerSubscriptionSentPush(*user)
	utils.SuccessResponse(c, http.StatusOK, "订阅邮件已加入队列", nil)
}

func sendCustomerSubscriptionSentPush(user models.User) {
	notificationService := notification.NewNotificationService()
	if notification.ShouldSendCustomerNotificationToUser(&user, "subscription_sent", notification.ChannelSystem) {
		_ = notificationService.CreateUserSystemNotification(&user, "subscription_sent", "订阅已发送", "服务配置信息已发送，请查收通知渠道。")
	}
}

func ConvertSubscriptionToBalance(c *gin.Context) {
	user, ok := getCurrentUserOrError(c)
	if !ok {
		return
	}
	db := database.GetDB()
	var sub models.Subscription
	if err := db.Where("user_id = ?", user.ID).First(&sub).Error; err != nil {
		utils.ErrorResponse(c, http.StatusNotFound, "订阅不存在", err)
		return
	}

	ipAddress := utils.GetRealClientIP(c)
	var oldBalance, newBalance float64
	var convertedAmount, dailyPrice, originalPkgPrice float64
	var days, originalPkgDays int
	var subID uint

	txErr := db.Transaction(func(tx *gorm.DB) error {
		// 在事务内用 FOR UPDATE 重新锁定订阅行与用户行，防止并发双花
		var lockedSub models.Subscription
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ?", user.ID).First(&lockedSub).Error; err != nil {
			return fmt.Errorf("锁定订阅失败: %v", err)
		}

		// 事务内复核：订阅必须仍存在且未过期
		if !lockedSub.ExpireTime.After(utils.GetBeijingTime()) {
			return fmt.Errorf("订阅已过期")
		}

		var lockedUser models.User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&lockedUser, user.ID).Error; err != nil {
			return fmt.Errorf("锁定用户失败: %v", err)
		}

		convertedAmount, days, dailyPrice, originalPkgDays, originalPkgPrice = calculateSubscriptionValue(db, lockedSub, user.ID)
		oldBalance = lockedUser.Balance
		newBalance = lockedUser.Balance + convertedAmount

		// 原子累加余额，避免读改写竞态
		if err := tx.Model(&models.User{}).Where("id = ?", user.ID).
			Update("balance", gorm.Expr("balance + ?", convertedAmount)).Error; err != nil {
			return fmt.Errorf("更新余额失败: %v", err)
		}

		// 删除订阅：RowsAffected==0 说明已被并发请求删除，回滚本次入账
		result := tx.Delete(&lockedSub)
		if result.Error != nil {
			return fmt.Errorf("删除订阅失败: %v", result.Error)
		}
		if result.RowsAffected == 0 {
			return fmt.Errorf("订阅已被处理，请刷新后重试")
		}
		subID = lockedSub.ID
		return nil
	})
	if txErr != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, txErr.Error(), txErr)
		return
	}

	// 记录余额日志（带超时）
	userID := user.ID
	go func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()

		if err := utils.CreateBalanceLog(
			user.ID,
			"refund",
			convertedAmount,
			oldBalance,
			newBalance,
			nil,
			nil,
			fmt.Sprintf("订阅转换为余额，订阅ID: %d", subID),
			"user",
			&userID,
			ipAddress,
		); err != nil {
			select {
			case <-ctx.Done():
				// 超时，不记录错误
			default:
				log.Printf("failed to create balance log: %v", err)
			}
		}
	}(context.Background())

	// 记录订阅日志
	beforeData := map[string]interface{}{
		"subscription_id": subID,
		"expire_time":     utils.FormatBeijingLayout(sub.ExpireTime, TimeLayout),
	}
	asyncSubscriptionLog(subID, user.ID, "delete", "user", &user.ID, ipAddress, beforeData, nil, "订阅转换为余额")

	utils.SuccessResponse(c, http.StatusOK, "已转换为余额", gin.H{
		"converted_amount":       convertedAmount,
		"balance_added":          convertedAmount,
		"new_balance":            newBalance,
		"remaining_days":         days,
		"daily_price":            dailyPrice,
		"original_package_price": originalPkgPrice,
		"original_package_days":  originalPkgDays,
	})
}

func ExportSubscriptions(c *gin.Context) {
	var subs []models.Subscription
	if err := database.GetDB().Preload("User").Find(&subs).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "获取列表失败", err)
		return
	}
	var csv strings.Builder
	csv.WriteString("\xEF\xBB\xBFID,用户ID,用户名,邮箱,订阅地址,状态,是否激活,设备限制,当前设备,到期时间,创建时间\n")
	for _, s := range subs {
		active := "是"
		if !s.IsActive {
			active = "否"
		}
		csv.WriteString(fmt.Sprintf("%d,%d,%s,%s,%s,%s,%s,%d,%d,%s,%s\n",
			s.ID, s.UserID,
			utils.SanitizeCSVField(s.User.Username),
			utils.SanitizeCSVField(s.User.Email),
			utils.SanitizeCSVField(s.SubscriptionURL), s.Status, active,
			s.DeviceLimit, s.CurrentDevices, utils.FormatBeijingLayout(s.ExpireTime, TimeLayout), utils.FormatBeijingLayout(s.CreatedAt, TimeLayout)))
	}
	c.Header("Content-Type", "text/csv; charset=utf-8")
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=subscriptions_%s.csv", utils.GetBeijingTime().Format("20060102")))
	c.Data(http.StatusOK, "text/csv; charset=utf-8", []byte(csv.String()))
}

// resetEmailPayload 订阅重置邮件的静态内容。
// 由 handler 在请求内同步构建，异步发信只读这份数据 —— 不能在 goroutine 里
// 继续使用 *gin.Context：请求结束后它会被回收复用，读写即是数据竞争。
type resetEmailPayload struct {
	Univ, Clash, Exp, ResetTime string
	AllURLs                     gin.H
}

func buildResetEmailPayload(c *gin.Context, sub models.Subscription) resetEmailPayload {
	univ, clash := getSubscriptionURLs(c, sub.SubscriptionURL)
	exp := "未设置"
	if !sub.ExpireTime.IsZero() {
		exp = utils.FormatBeijingLayout(sub.ExpireTime, TimeLayout)
	}
	return resetEmailPayload{
		Univ:      univ,
		Clash:     clash,
		Exp:       exp,
		ResetTime: utils.FormatBeijingTime(utils.GetBeijingTime()),
		AllURLs:   getMultiClientSubscriptionURLs(c, sub.SubscriptionURL),
	}
}

func sendResetEmail(p resetEmailPayload, user models.User, reason string) {
	univ, clash, allURLs := p.Univ, p.Clash, p.AllURLs
	exp, resetTime := p.Exp, p.ResetTime
	content := email.NewEmailTemplateBuilder().GetMultiSubscriptionResetTemplate(user.Username, map[string]string{
		"universal":    univ,
		"clash":        clash,
		"stash":        toString(allURLs["stash_url"]),
		"surge":        toString(allURLs["surge_url"]),
		"quantumultx":  toString(allURLs["quantumultx_url"]),
		"loon":         toString(allURLs["loon_url"]),
		"singbox":      toString(allURLs["singbox_url"]),
		"shadowrocket": toString(allURLs["shadowrocket_url"]),
	}, exp, resetTime, reason)
	if notification.ShouldSendCustomerNotificationToUser(&user, "subscription_reset", notification.ChannelEmail) {
		_ = email.NewEmailService().QueueEmail(user.Email, "订阅重置通知", content, "subscription_reset")
	}
	notificationService := notification.NewNotificationService()
	data := map[string]interface{}{"username": user.Username, "email": user.Email, "reset_time": resetTime}
	if notification.ShouldSendCustomerNotificationToUser(&user, "subscription_reset", notification.ChannelSystem) {
		_ = notificationService.CreateUserSystemNotification(&user, "subscription_reset", "订阅已重置", "您的订阅地址已重置，请及时更新客户端配置。")
	}
	_ = notificationService.SendAdminNotification("subscription_reset", data)
}

func queueSubEmail(c *gin.Context, sub models.Subscription, user models.User) error {
	univ, clash := getSubscriptionURLs(c, sub.SubscriptionURL)
	allURLs := getMultiClientSubscriptionURLs(c, sub.SubscriptionURL)
	exp, days := "未设置", 0
	if !sub.ExpireTime.IsZero() {
		exp = utils.FormatBeijingLayout(sub.ExpireTime, TimeLayout)
		days, _ = utils.RemainingDays(sub.ExpireTime, utils.GetBeijingTime())
	}
	content := email.NewEmailTemplateBuilder().GetMultiSubscriptionTemplate(user.Username, map[string]string{
		"universal":    univ,
		"clash":        clash,
		"stash":        toString(allURLs["stash_url"]),
		"surge":        toString(allURLs["surge_url"]),
		"quantumultx":  toString(allURLs["quantumultx_url"]),
		"loon":         toString(allURLs["loon_url"]),
		"singbox":      toString(allURLs["singbox_url"]),
		"shadowrocket": toString(allURLs["shadowrocket_url"]),
	}, exp, days, sub.DeviceLimit, sub.CurrentDevices)
	if !notification.ShouldSendCustomerNotificationToUser(&user, "subscription_sent", notification.ChannelEmail) {
		return nil
	}
	return email.NewEmailService().QueueEmail(user.Email, "服务配置信息", content, "subscription")
}

func BatchDeleteSubscriptions(c *gin.Context) {
	var req struct {
		SubscriptionIDs []uint `json:"subscription_ids" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "请求参数错误", err)
		return
	}
	if len(req.SubscriptionIDs) == 0 {
		utils.ErrorResponse(c, http.StatusBadRequest, "请选择要删除的订阅", nil)
		return
	}

	db := database.GetDB()

	// 获取要删除的订阅信息（用于日志）
	var subsToDelete []models.Subscription
	db.Where("id IN ?", req.SubscriptionIDs).Find(&subsToDelete)

	tx := db.Begin()
	// 使用 Where("subscription_id IN ?") 优化批量删除逻辑
	if err := tx.Where("subscription_id IN ?", req.SubscriptionIDs).Delete(&models.Device{}).Error; err != nil {
		tx.Rollback()
		utils.ErrorResponse(c, http.StatusInternalServerError, "删除订阅设备失败", err)
		return
	}
	if err := tx.Where("subscription_id IN ?", req.SubscriptionIDs).Delete(&models.SubscriptionReset{}).Error; err != nil {
		tx.Rollback()
		utils.ErrorResponse(c, http.StatusInternalServerError, "删除订阅重置记录失败", err)
		return
	}
	if err := tx.Where("id IN ?", req.SubscriptionIDs).Delete(&models.Subscription{}).Error; err != nil {
		tx.Rollback()
		utils.ErrorResponse(c, http.StatusInternalServerError, "删除订阅失败", err)
		return
	}
	if err := tx.Commit().Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "删除操作失败", err)
		return
	}

	// 记录日志
	ipAddress := utils.GetRealClientIP(c)
	adminUser, _ := middleware.GetCurrentUser(c)
	var actionByUserID *uint
	actionBy := "admin"
	if adminUser != nil {
		actionByUserID = &adminUser.ID
	}

	for _, sub := range subsToDelete {
		beforeData := map[string]interface{}{
			"subscription_id": sub.ID,
			"user_id":         sub.UserID,
			"expire_time":     utils.FormatBeijingLayout(sub.ExpireTime, TimeLayout),
		}
		asyncSubscriptionLog(sub.ID, sub.UserID, "delete", actionBy, actionByUserID, ipAddress, beforeData, nil, "批量删除订阅")
		clearSubConfigCacheAsync(sub.SubscriptionURL)
	}
	utils.CreateAuditLog(c, "batch_delete_subscriptions", "subscription", 0,
		fmt.Sprintf("管理员批量删除 %d 个订阅", len(req.SubscriptionIDs)),
		map[string]interface{}{"subscription_ids": req.SubscriptionIDs, "count": len(req.SubscriptionIDs)}, nil)
	utils.SuccessResponse(c, http.StatusOK, fmt.Sprintf("成功删除 %d 个订阅", len(req.SubscriptionIDs)), nil)
}

func BatchEnableSubscriptions(c *gin.Context) {
	batchUpdateSubscriptionStatus(c, true, "active")
}

func BatchDisableSubscriptions(c *gin.Context) {
	batchUpdateSubscriptionStatus(c, false, "inactive")
}

func batchUpdateSubscriptionStatus(c *gin.Context, isActive bool, status string) {
	var req struct {
		SubscriptionIDs []uint `json:"subscription_ids" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "请求参数错误", err)
		return
	}
	if len(req.SubscriptionIDs) == 0 {
		utils.ErrorResponse(c, http.StatusBadRequest, "请选择订阅", nil)
		return
	}

	db := database.GetDB()
	var subsToUpdate []models.Subscription
	db.Where("id IN ?", req.SubscriptionIDs).Find(&subsToUpdate)

	res := db.Model(&models.Subscription{}).Where("id IN ?", req.SubscriptionIDs).Updates(map[string]interface{}{
		"is_active": isActive,
		"status":    status,
	})
	if res.Error != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "操作失败", res.Error)
		return
	}

	// 记录日志
	ipAddress := utils.GetRealClientIP(c)
	adminUser, _ := middleware.GetCurrentUser(c)
	var actionByUserID *uint
	actionBy := "admin"
	if adminUser != nil {
		actionByUserID = &adminUser.ID
	}
	actionType := "activate"
	if !isActive {
		actionType = "deactivate"
	}

	actionName := "激活"
	if !isActive {
		actionName = "停用"
	}

	for _, sub := range subsToUpdate {
		beforeData := map[string]interface{}{
			"is_active": sub.IsActive,
			"status":    sub.Status,
		}
		afterData := map[string]interface{}{
			"is_active": isActive,
			"status":    status,
		}
		asyncSubscriptionLog(sub.ID, sub.UserID, actionType, actionBy, actionByUserID, ipAddress, beforeData, afterData, fmt.Sprintf("批量%s订阅", actionName))
		clearSubConfigCacheAsync(sub.SubscriptionURL)
	}
	// 构建批量操作详情
	subDetails := make([]map[string]interface{}, 0, len(subsToUpdate))
	for _, sub := range subsToUpdate {
		subDetails = append(subDetails, map[string]interface{}{
			"subscription_id": sub.ID,
			"user_id":         sub.UserID,
		})
	}
	utils.CreateAuditLog(c, "batch_update_subscriptions_status", "subscription", 0,
		fmt.Sprintf("管理员批量%s %d 个订阅", actionName, res.RowsAffected),
		map[string]interface{}{
			"subscription_ids": req.SubscriptionIDs,
			"details":          subDetails,
		},
		map[string]interface{}{
			"is_active": isActive,
			"status":    status,
			"count":     res.RowsAffected,
		})
	utils.SuccessResponse(c, http.StatusOK, fmt.Sprintf("成功操作 %d 个订阅", res.RowsAffected), nil)
}

func BatchResetSubscriptions(c *gin.Context) {
	var req struct {
		SubscriptionIDs []uint `json:"subscription_ids" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "请求参数错误", err)
		return
	}
	if len(req.SubscriptionIDs) == 0 {
		utils.ErrorResponse(c, http.StatusBadRequest, "请选择要重置的订阅", nil)
		return
	}

	db := database.GetDB()
	var subscriptions []models.Subscription
	if err := db.Where("id IN ?", req.SubscriptionIDs).Preload("User").Find(&subscriptions).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "获取订阅信息失败", err)
		return
	}

	successCount, failCount := 0, 0
	adminUsername := getCurrentAdminUsername(c)

	ipAddress := utils.GetRealClientIP(c)
	adminUser, _ := middleware.GetCurrentUser(c)
	var adminUserID *uint
	if adminUser != nil {
		adminUserID = &adminUser.ID
	}
	for _, sub := range subscriptions {
		subCopy := sub
		if err := performSubscriptionReset(db, &subCopy, "admin_batch_reset", "管理员批量重置订阅地址", adminUsername, adminUserID, ipAddress); err != nil {
			failCount++
			continue
		}
		payload := buildResetEmailPayload(c, subCopy)
		go sendResetEmail(payload, subCopy.User, "管理员批量重置")
		successCount++
	}
	utils.CreateAuditLog(c, "batch_reset_subscriptions", "subscription", 0,
		fmt.Sprintf("管理员批量重置 %d 个订阅，成功 %d 失败 %d", len(req.SubscriptionIDs), successCount, failCount),
		map[string]interface{}{
			"subscription_ids": req.SubscriptionIDs,
			"total":            len(req.SubscriptionIDs),
		},
		map[string]interface{}{
			"success_count": successCount,
			"fail_count":    failCount,
		})
	utils.SuccessResponse(c, http.StatusOK, fmt.Sprintf("成功重置 %d 个订阅，失败 %d 个", successCount, failCount), gin.H{
		"success_count": successCount,
		"fail_count":    failCount,
	})
}

func BatchSendAdminSubEmail(c *gin.Context) {
	var req struct {
		SubscriptionIDs []uint `json:"subscription_ids" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "请求参数错误", err)
		return
	}
	if len(req.SubscriptionIDs) == 0 {
		utils.ErrorResponse(c, http.StatusBadRequest, "请选择订阅", nil)
		return
	}

	var subscriptions []models.Subscription
	if err := database.GetDB().Where("id IN ?", req.SubscriptionIDs).Preload("User").Find(&subscriptions).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "获取订阅信息失败", err)
		return
	}

	successCount, failCount := 0, 0
	emailTargets := make([]map[string]interface{}, 0, len(subscriptions))
	for _, sub := range subscriptions {
		if err := queueSubEmail(c, sub, sub.User); err != nil {
			failCount++
			continue
		}
		emailTargets = append(emailTargets, map[string]interface{}{
			"user_id":         sub.UserID,
			"username":        sub.User.Username,
			"email":           sub.User.Email,
			"subscription_id": sub.ID,
		})
		successCount++
	}
	utils.CreateAuditLog(c, "batch_send_subscription_email", "subscription", 0,
		fmt.Sprintf("管理员批量发送订阅邮件 %d 封，成功 %d 失败 %d", len(subscriptions), successCount, failCount),
		map[string]interface{}{
			"subscription_ids": req.SubscriptionIDs,
			"total":            len(subscriptions),
			"targets":          emailTargets,
		}, nil)
	utils.SuccessResponse(c, http.StatusOK, fmt.Sprintf("成功发送 %d 封邮件，失败 %d 封", successCount, failCount), gin.H{
		"success_count": successCount,
		"fail_count":    failCount,
	})
}

func GetExpiringSubscriptions(c *gin.Context) {
	db := database.GetDB()
	days, _ := strconv.Atoi(c.DefaultQuery("days", "7"))
	if days <= 0 {
		days = 7
	}
	filter := c.Query("filter")
	now := utils.GetBeijingTime()
	endDate := now.AddDate(0, 0, days)

	query := db.Where("expire_time IS NOT NULL AND expire_time > ? AND expire_time <= ?", now, endDate).
		Where("is_active = ?", true).Preload("User").Order("expire_time ASC")

	if filter != "" && filter != "all" {
		switch filter {
		case "today":
			todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
			query = query.Where("expire_time >= ? AND expire_time < ?", todayStart, todayStart.AddDate(0, 0, 1))
		case "1-3":
			query = query.Where("expire_time > ? AND expire_time <= ?", now, now.AddDate(0, 0, 3))
		case "4-7":
			query = query.Where("expire_time > ? AND expire_time <= ?", now.AddDate(0, 0, 3), now.AddDate(0, 0, 7))
		}
	}

	var subscriptions []models.Subscription
	if err := query.Find(&subscriptions).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "查询失败", err)
		return
	}

	result := make([]gin.H, 0, len(subscriptions))
	for _, sub := range subscriptions {
		daysUntilExpire := 0
		if !sub.ExpireTime.IsZero() {
			daysUntilExpire, _ = utils.RemainingDays(sub.ExpireTime, now)
		}
		userInfo := gin.H{"id": 0, "username": "用户已删除", "email": "", "last_login": ""}
		if sub.User.ID > 0 {
			userInfo["id"] = sub.User.ID
			userInfo["username"] = sub.User.Username
			userInfo["email"] = sub.User.Email
			if sub.User.LastLogin.Valid {
				userInfo["last_login"] = utils.FormatBeijingLayout(sub.User.LastLogin.Time, TimeLayout)
			}
		}

		result = append(result, gin.H{
			"id":                sub.ID,
			"user_id":           sub.UserID,
			"username":          userInfo["username"],
			"email":             userInfo["email"],
			"last_login":        userInfo["last_login"],
			"expire_time":       utils.FormatBeijingLayout(sub.ExpireTime, TimeLayout),
			"days_until_expire": daysUntilExpire,
		})
	}
	utils.SuccessResponse(c, http.StatusOK, "", result)
}

// ==========================================
// 订阅配置管理
// ==========================================

// kickedDeviceFullMessage 生成「设备被移除且名额已满」的拒绝文案。
//
// 为什么不用旧的「此设备已被移除并踢下线,如需继续使用请重新登录或联系客服」：
//   - 名额已满时「重新登录」并不能解决问题（恢复需要空名额），文案必须给出
//     可执行的下一步（先删闲置设备）；
//   - 客户端按关键词分类：带「设备 + 已达」会落到「设备数量已达上限」引导面板
//     （MoneyFly ≥2.2.15 直接给「设备管理」入口），避免误导用户反复重登。
func kickedDeviceFullMessage(subscription *models.Subscription) string {
	count, _ := device.CountOnlineDevices(database.GetDB(), subscription.ID)
	return fmt.Sprintf("设备数量已达上限（当前 %d/%d），本机无法自动恢复。请先在「设备管理」删除不再使用的设备后重试，或重新登录。",
		count, subscription.DeviceLimit)
}

func validateSubscription(subscription *models.Subscription, user *models.User, db *gorm.DB, clientIP, userAgent string, mfHeaders map[string]string) (string, int, int, bool) {
	now := utils.GetBeijingTime()

	isExpired := subscription.ExpireTime.Before(now)
	isInactive := !subscription.IsActive || subscription.Status != "active"
	isSpecialValid := user.SpecialNodeExpiresAt.Valid && user.SpecialNodeExpiresAt.Time.After(now)

	if isExpired && !isSpecialValid {
		return fmt.Sprintf("订阅已过期(到期时间:%s)，请续费", utils.FormatBeijingLayout(subscription.ExpireTime, DateFormat)), 0, subscription.DeviceLimit, false
	}
	if isInactive {
		return "订阅已失效或被禁用，请联系客服", 0, subscription.DeviceLimit, false
	}

	// 名额判定用「在线设备数」（15 分钟窗口）：第三方客户端换网络会多登记一行，
	// 若按历史行数计名额，用户只是切个 WiFi 就会被判超限断连。
	count, _ := device.CountOnlineDevices(db, subscription.ID)

	// 如果用户开启了不限制设备数量，跳过设备数量限制检查
	if user.SpecialNodeUnlimitedDevices {
		return "", int(count), subscription.DeviceLimit, true
	}

	// 上限 0 = 拒绝（不是"不限制"）：不给任何设备放行，客户端只会拿到错误节点
	if subscription.DeviceLimit == 0 {
		return "设备数量限制为0，无法使用服务", int(count), subscription.DeviceLimit, false
	}

	if subscription.DeviceLimit > 0 && int(count) >= subscription.DeviceLimit {
		currentDevice, isCurrentDeviceExists, err := device.NewDeviceManager().FindExistingDeviceWithHeaders(subscription.ID, userAgent, clientIP, mfHeaders)
		if err != nil {
			return "设备校验失败，请稍后重试", int(count), subscription.DeviceLimit, false
		}

		if !isCurrentDeviceExists {
			return fmt.Sprintf("设备数量超过限制(当前%d/限制%d)，无法添加新设备", count, subscription.DeviceLimit), int(count), subscription.DeviceLimit, false
		}

		var allowedDevices []models.Device
		db.Where("subscription_id = ? AND is_active = ?", subscription.ID, true).
			Order("last_access DESC").
			Limit(subscription.DeviceLimit).
			Find(&allowedDevices)

		isAllowed := false
		for _, allowedDevice := range allowedDevices {
			if allowedDevice.ID == currentDevice.ID {
				isAllowed = true
				break
			}
		}

		if !isAllowed {
			return fmt.Sprintf("设备数量超过限制(当前%d/限制%d)，此设备不在允许范围内", count, subscription.DeviceLimit), int(count), subscription.DeviceLimit, false
		}
	}

	return "", int(count), subscription.DeviceLimit, true
}

func GetSubscriptionConfig(c *gin.Context) {
	// 订阅内容必须实时反映节点增删，禁止任何客户端/代理缓存
	c.Header("Cache-Control", "no-store, no-cache, must-revalidate")
	c.Header("Pragma", "no-cache")

	if shouldBlockBrowserSubscriptionAccess(c) {
		respondEmptySubscriptionForBrowser(c)
		return
	}

	// Clash 订阅是公开的，通过 subscription_url 访问，不需要登录
	clashURL := c.Param("url")
	db := database.GetDB()
	baseURL := utils.GetBuildBaseURL(c.Request, db)
	var subscription models.Subscription

	// 通过 subscription_url 查找订阅
	if err := db.Where("subscription_url = ?", clashURL).First(&subscription).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			utils.CreateBusinessLogAsync(c, "subscription_pull_not_found", "订阅拉取: token 无效或订阅不存在", "warning", nil)
			// 老地址也要回一份 Clash 能解析的占位配置，否则客户端更新失败会继续用旧节点
			message, revoked := revokedSubscriptionMessage(db, clashURL)
			if !revoked {
				message = "订阅地址无效或已失效，请到官网复制最新地址"
			}
			c.String(200, GeneratePlaceholderClashConfig(baseURL, message))
			return
		}
		utils.CreateBusinessLogAsync(c, "subscription_pull_query_failed", "订阅拉取: 查询订阅失败", "error", map[string]interface{}{"reason": err.Error()})
		c.String(200, GeneratePlaceholderClashConfig(baseURL, "订阅查询失败，请稍后重试"))
		return
	}

	// 验证订阅状态
	now := utils.GetBeijingTime()
	isExpired := subscription.ExpireTime.Before(now)
	isInactive := !subscription.IsActive || subscription.Status != "active"

	// 检查用户是否有特殊节点权限
	var user models.User
	var isSpecialValid bool
	if err := db.First(&user, subscription.UserID).Error; err == nil {
		isSpecialValid = user.SpecialNodeExpiresAt.Valid && user.SpecialNodeExpiresAt.Time.After(now)
	}

	if isExpired && !isSpecialValid {
		c.String(200, GeneratePlaceholderClashConfig(baseURL, fmt.Sprintf("订阅已过期（%s 到期），请续费", utils.FormatBeijingLayout(subscription.ExpireTime, DateFormat))))
		return
	}
	if isInactive {
		c.String(200, GeneratePlaceholderClashConfig(baseURL, "订阅已被禁用或状态异常，请联系客服"))
		return
	}

	clientIP := utils.GetRealClientIP(c)
	userAgent := c.GetHeader("User-Agent")

	// 设备管理逻辑（类似 GetUniversalSubscription）
	deviceManager := device.NewDeviceManager()
	mfHeaders := extractMFHeaders(c)
	_, deviceExists, findDeviceErr := deviceManager.FindExistingDeviceWithHeaders(subscription.ID, userAgent, clientIP, mfHeaders)
	if findDeviceErr != nil {
		log.Printf("failed to check existing device: %v", findDeviceErr)
	}

	// 被踢下线检查：该设备曾被从设备列表删除（软删 + KickedAt）。
	//
	// 2026-09-21 生产事故修复：旧逻辑无条件 403，而代码里没有任何地方清除
	// kicked_at → 软删行等于永久黑名单（线上 148 个有效订阅被锁死，名额根本
	// 没用满也照锁）。现在走 ResolveKickGate：设备已在活跃列表 → 放行；
	// 名额未满 → 自动恢复该设备并放行；名额已满 → 才拒绝并引导先删闲置设备。
	kickGate, kickErr := deviceManager.ResolveKickGate(subscription.ID, subscription.DeviceLimit, user.SpecialNodeUnlimitedDevices, userAgent, clientIP, mfHeaders)
	if kickErr != nil {
		log.Printf("failed to resolve kick gate: %v", kickErr)
	}
	if kickGate.Blocked {
		utils.CreateBusinessLogAsync(c, "subscription_pull_device_kicked", "订阅拉取: 设备被移除且名额已满，拒绝", "warning",
			map[string]interface{}{"subscription_id": subscription.ID, "device_id": kickGate.DeviceID, "reason": kickGate.Reason})
		// 不再 403：回一份占位配置，客户端能更新（覆盖旧节点）但拿不到可用节点
		c.String(200, GeneratePlaceholderClashConfig(baseURL, kickedDeviceFullMessage(&subscription)))
		return
	}
	if kickGate.Revived {
		utils.CreateBusinessLogAsync(c, "device_auto_revive", "订阅拉取: 已自动恢复被移除的设备（名额未满）", "info",
			map[string]interface{}{"subscription_id": subscription.ID, "device_id": kickGate.DeviceID})
	}

	count, _ := device.CountOnlineDevices(db, subscription.ID)

	// 检查设备限制（不拦截请求，交由 GenerateClashConfig 返回 YAML 格式错误节点）
	// 上限 0 = 拒绝：不登记任何新设备（下发错误节点由配置生成环节完成）
	shouldRecord := true
	if !deviceExists && !user.SpecialNodeUnlimitedDevices {
		if subscription.DeviceLimit == 0 ||
			(subscription.DeviceLimit > 0 && int(count) >= subscription.DeviceLimit) {
			shouldRecord = false
		}
	}

	// 异步记录设备访问和更新计数（不阻塞配置返回，带超时）。
	// 注意用 Background：handler 返回后请求 ctx 会被取消，带它做异步写库必然失败。
	if shouldRecord {
		go func(ctx context.Context, subID, userID uint, ua, ip string, mfh map[string]string) {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()

			markSubscriptionFetchAsync(userID, ua, ip, "clash")
			if _, err := deviceManager.RecordDeviceAccessWithHeaders(subID, userID, ua, ip, "clash", mfh); err != nil {
				select {
				case <-ctx.Done():
					// 超时，不记录错误
				default:
					log.Printf("failed to record device access: %v", err)
				}
			}
		}(context.Background(), subscription.ID, subscription.UserID, userAgent, clientIP, mfHeaders)

		go func(ctx context.Context, subID uint) {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()

			db := database.GetDB()
			if err := db.WithContext(ctx).Model(&models.Subscription{}).Where("id = ?", subID).
				Update("clash_count", gorm.Expr("clash_count + ?", 1)).Error; err != nil {
				select {
				case <-ctx.Done():
					// 超时，不记录错误
				default:
					log.Printf("failed to update clash count: %v", err)
				}
			}
		}(context.Background(), subscription.ID)
	}

	// 记录订阅访问日志（含设备信息）
	// 与 GetUniversalSubscription / GetClientSubscribeXBoardCompat 对齐：
	// 设备超限（shouldRecord=false）时不写 access 日志，避免超限设备反复拉取刷日志
	if shouldRecord {
		go func(ctx context.Context, subID, userID uint, ua, ip, subType string) {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			dm := device.NewDeviceManager()
			devInfo := dm.ParseUserAgent(ua)
			logData := map[string]interface{}{
				"type":          subType,
				"software_name": devInfo.SoftwareName,
				"software_ver":  devInfo.SoftwareVersion,
				"os_name":       devInfo.OSName,
				"device_name":   devInfo.DeviceName,
			}
			_ = utils.CreateSubscriptionLog(subID, userID, "access", "user", nil, ip, nil, logData,
				fmt.Sprintf("[%s] %s %s", subType, devInfo.SoftwareName, devInfo.DeviceName))
		}(context.Background(), subscription.ID, subscription.UserID, userAgent, clientIP, "clash")
	}

	// 生成 Clash 配置
	configService := config_update.NewConfigUpdateService()
	config, subCtx, err := configService.GenerateClashConfigWithContext(clashURL, clientIP, userAgent, extractMFHeaders(c))
	if err != nil {
		c.String(200, GeneratePlaceholderClashConfig(baseURL, "配置生成失败，请到官网重新复制订阅地址"))
		return
	}

	// 生成订阅名称（用于 HTTP 响应头）：优先复用生成过程中的 ctx（省掉整套再查一遍）；
	// 仅当命中缓存（ctx 为 nil）时才补查一次。
	if subCtx == nil {
		subCtx = configService.GetSubscriptionContext(clashURL, clientIP, userAgent, extractMFHeaders(c))
	}
	subscriptionName := configService.GenerateSubscriptionName(subCtx)

	// 生成文件名（格式：到期时间2026-02-XX 或 无限期订阅）
	fileName := subscriptionName
	if strings.HasPrefix(subscriptionName, "到期: ") {
		// 将 "到期: 2026-02-XX" 转换为 "到期时间2026-02-XX"
		fileName = "到期时间" + strings.TrimPrefix(subscriptionName, "到期: ")
	} else if subscriptionName == "无限期订阅" {
		fileName = "无限期订阅"
	}

	// URL 编码文件名（用于 Content-Disposition 头部）
	encodedName := url.QueryEscape(fileName)

	// 返回 YAML 格式的 Clash 配置
	c.Header("Content-Type", "text/yaml; charset=utf-8")

	// 1. 标准头部 (告诉浏览器和客户端这是个文件，且指定文件名)
	// 注意：filename*=UTF-8'' 这种格式能最好地兼容中文
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename*=UTF-8''%s.yaml", encodedName))

	// 2. 兼容性头部 (部分客户端读取此字段)
	c.Header("Subscription-Title", subscriptionName)
	// Shadowrocket 等客户端要求 profile-title 用 base64: 前缀（明文含中文时会被忽略，
	// 客户端就退回显示「到期时间 xxx」）—— 这里统一 base64 编码，Clash/mihomo 同样支持。
	c.Header("Profile-Title", "base64:"+base64.StdEncoding.EncodeToString([]byte(subscriptionName)))

	// 3. 不再发送 Subscription-Userinfo 头（不含流量 upload/download/total 与到期 expire），
	//    让客户端只显示"更新时间: X 分钟/小时前"，不显示流量与到期时间

	// 4. 更新间隔头部：Clash / mihomo 规范里 **单位是小时**（客户端按 小时×60 显示成分钟），
	//    所以 1 = 60 分钟。以前这里写 60，被客户端当成 60 小时 → 显示「3600 分钟」。
	c.Header("Profile-Update-Interval", "1")

	// 5. 最后更新时间（Unix 时间戳）= 本次配置生成时间
	//    客户端据此显示相对更新时间（如"3 分钟前 / 1 小时前"），并随自动更新保持新鲜
	c.Header("Profile-Update-Time", fmt.Sprintf("%d", time.Now().Unix()))

	c.String(200, config)
}

func UpdateSubscriptionConfig(c *gin.Context) {
	user, ok := getCurrentUserOrError(c)
	if !ok {
		return
	}

	db := database.GetDB()
	var subscription models.Subscription
	if err := db.Where("user_id = ? AND is_active = ?", user.ID, true).Order("created_at DESC").First(&subscription).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			utils.ErrorResponse(c, http.StatusNotFound, "未找到有效订阅", nil)
			return
		}
		utils.ErrorResponse(c, http.StatusInternalServerError, "查询订阅失败", err)
		return
	}

	clientIP := utils.GetRealClientIP(c)
	userAgent := c.GetHeader("User-Agent")

	message, deviceCount, deviceLimit, isValid := validateSubscription(&subscription, user, db, clientIP, userAgent, extractMFHeaders(c))
	if !isValid {
		utils.CreateBusinessLogAsync(c, "subscription_validation_failed", "订阅校验未通过: "+message, "warning", map[string]interface{}{
			"user_id": user.ID, "subscription_id": subscription.ID, "reason": message,
		})
		utils.ErrorResponse(c, http.StatusBadRequest, message, nil)
		return
	}

	config, err := config_update.NewConfigUpdateService().GenerateClashConfig(subscription.SubscriptionURL, clientIP, userAgent, extractMFHeaders(c))
	if err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "生成订阅配置失败", err)
		return
	}

	subscriptionURL := utils.GenerateSubscriptionURL()
	subscription.SubscriptionURL = subscriptionURL
	if err := db.Save(&subscription).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "更新订阅URL失败", err)
		return
	}

	encodedConfig := base64.StdEncoding.EncodeToString([]byte(config))
	utils.SuccessResponse(c, http.StatusOK, "订阅配置更新成功", gin.H{
		"config":           encodedConfig,
		"subscription_id":  subscription.ID,
		"subscription_url": subscriptionURL,
		"device_count":     deviceCount,
		"device_limit":     deviceLimit,
	})
}

func GetUniversalSubscription(c *gin.Context) {
	// 订阅内容必须实时反映节点增删，禁止任何客户端/代理缓存
	c.Header("Cache-Control", "no-store, no-cache, must-revalidate")
	c.Header("Pragma", "no-cache")

	if shouldBlockBrowserSubscriptionAccess(c) {
		respondEmptySubscriptionForBrowser(c)
		return
	}

	uurl := c.Param("url")
	db := database.GetDB()
	baseURL := utils.GetBuildBaseURL(c.Request, db)
	var sub models.Subscription

	// 统一处理订阅查找和设备记录逻辑
	if err := db.Where("subscription_url = ?", uurl).First(&sub).Error; err == nil {
		deviceIP := utils.GetRealClientIP(c)
		deviceUA := c.GetHeader("User-Agent")
		deviceManager := device.NewDeviceManager()
		mfHeaders2 := extractMFHeaders(c)

		// 加载用户信息以检查不限制设备标志（踢下线判定也需要它）
		var user models.User
		unlimitedDevices := false
		if err := db.First(&user, sub.UserID).Error; err == nil {
			unlimitedDevices = user.SpecialNodeUnlimitedDevices
		}

		// 被踢下线检查：该设备曾被从设备列表删除（软删 + KickedAt）。
		// 见 ResolveKickGate：设备已在列表 → 放行；名额未满 → 自动恢复并放行；
		// 名额已满 → 才 403（旧的"永久黑名单"语义已废弃）。
		kickGate, kickErr := deviceManager.ResolveKickGate(sub.ID, sub.DeviceLimit, unlimitedDevices, deviceUA, deviceIP, mfHeaders2)
		if kickErr != nil {
			log.Printf("failed to resolve kick gate: %v", kickErr)
		}
		if kickGate.Blocked {
			utils.CreateBusinessLogAsync(c, "subscription_pull_device_kicked", "订阅拉取: 设备被移除且名额已满，拒绝", "warning",
				map[string]interface{}{"subscription_id": sub.ID, "device_id": kickGate.DeviceID, "reason": kickGate.Reason})
			c.String(200, GeneratePlaceholderBase64Config(baseURL, kickedDeviceFullMessage(&sub)))
			return
		}
		if kickGate.Revived {
			utils.CreateBusinessLogAsync(c, "device_auto_revive", "订阅拉取: 已自动恢复被移除的设备（名额未满）", "info",
				map[string]interface{}{"subscription_id": sub.ID, "device_id": kickGate.DeviceID})
		}

		_, deviceExists, findDeviceErr := deviceManager.FindExistingDeviceWithHeaders(sub.ID, deviceUA, deviceIP, mfHeaders2)
		if findDeviceErr != nil {
			log.Printf("failed to check existing device: %v", findDeviceErr)
		}

		count, _ := device.CountOnlineDevices(db, sub.ID)

		shouldRecord := true
		if !deviceExists && !unlimitedDevices {
			// 上限 0 = 拒绝：不登记新设备
			if sub.DeviceLimit == 0 ||
				(sub.DeviceLimit > 0 && int(count) >= sub.DeviceLimit) {
				shouldRecord = false
			}
		}

		// 异步记录设备访问和更新计数（不阻塞配置返回）
		if shouldRecord {
			go func(subID, userID uint, ua, ip string, mfh map[string]string) {
				markSubscriptionFetchAsync(userID, ua, ip, "universal")
				if _, err := deviceManager.RecordDeviceAccessWithHeaders(subID, userID, ua, ip, "universal", mfh); err != nil {
					log.Printf("failed to record device access: %v", err)
				}
			}(sub.ID, sub.UserID, deviceUA, deviceIP, mfHeaders2)

			go func(subID uint) {
				db := database.GetDB()
				db.Model(&models.Subscription{}).Where("id = ?", subID).
					Update("universal_count", gorm.Expr("universal_count + ?", 1))
			}(sub.ID)
			// 记录 Universal 订阅访问日志
			go func(ctx context.Context, subID, userID uint, ua, ip string) {
				ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				dm := device.NewDeviceManager()
				devInfo := dm.ParseUserAgent(ua)
				logData := map[string]interface{}{"type": "universal", "software_name": devInfo.SoftwareName, "software_ver": devInfo.SoftwareVersion, "os_name": devInfo.OSName, "device_name": devInfo.DeviceName}
				_ = utils.CreateSubscriptionLog(subID, userID, "access", "user", nil, ip, nil, logData,
					fmt.Sprintf("[universal] %s %s", devInfo.SoftwareName, devInfo.DeviceName))
			}(context.Background(), sub.ID, sub.UserID, deviceUA, deviceIP)
		}

		// 正常生成配置
		cfg, err := config_update.NewConfigUpdateService().GenerateUniversalConfig(uurl, deviceIP, deviceUA, "base64", mfHeaders2)
		if err != nil || strings.TrimSpace(cfg) == "" {
			c.String(200, GeneratePlaceholderBase64Config(baseURL, "配置生成失败，请到官网重新复制订阅地址"))
			return
		}
		// 订阅名带客户ID（Shadowrocket / 小火箭等客户端显示的订阅名之前只有"到期时间"，
		// 无法区分客户；这里用订阅编号前缀，和 Clash 端保持一致）。
		subDisplayName := fmt.Sprintf("%d ｜ 到期: %s", sub.ID, utils.FormatBeijingDate(sub.ExpireTime))
		c.Header("Profile-Title", "base64:"+base64.StdEncoding.EncodeToString([]byte(subDisplayName)))
		c.Header("Content-Disposition", fmt.Sprintf("attachment; filename*=UTF-8''%s.txt", url.QueryEscape(subDisplayName)))
		c.String(200, cfg)
		return
	}

	// 订阅未找到：旧地址同样返回可解析的占位节点，避免客户端保留旧节点
	message, revoked := revokedSubscriptionMessage(db, uurl)
	if !revoked {
		message = "订阅地址无效或已失效，请到官网复制最新地址"
	}
	c.String(200, GeneratePlaceholderBase64Config(baseURL, message))
}

func GetConfigUpdateStatus(c *gin.Context) {
	service := config_update.NewConfigUpdateService()
	status := service.GetStatus()
	utils.SuccessResponse(c, http.StatusOK, "", gin.H{
		"is_running":  status["is_running"],
		"last_update": status["last_update"],
		"next_update": status["next_update"],
	})
}

func GetConfigUpdateConfig(c *gin.Context) {
	db := database.GetDB()
	var configs []models.SystemConfig
	db.Where("category = ?", "config_update").Find(&configs)

	configMap := make(map[string]interface{})
	defaultConfig := map[string]interface{}{
		"urls":                 []string{},
		"filter_keywords":      []string{},
		"url_filter_flags":     []string{}, // 与 urls 一一对应："1"=启用过滤关键词 "0"=不过滤
		"enable_schedule":      false,
		"schedule_interval":    3600,
		"manual_node_position": -1,
	}

	var urlsConfig *models.SystemConfig

	for _, config := range configs {
		key := config.Key
		value := config.Value

		switch key {
		case "urls":
			urlsConfig = &config
		case "filter_keywords":
			urls := strings.Split(value, "\n")
			filtered := make([]string, 0)
			for _, url := range urls {
				if s := strings.TrimSpace(url); s != "" {
					filtered = append(filtered, s)
				}
			}
			configMap[key] = filtered
		case "url_filter_flags":
			// 按行解析 1/0 标记；非 1 视为 0（不过滤）
			raw := strings.Split(value, "\n")
			flags := make([]string, 0, len(raw))
			for _, line := range raw {
				if strings.TrimSpace(line) == "" {
					continue
				}
				if strings.TrimSpace(line) == "1" {
					flags = append(flags, "1")
				} else {
					flags = append(flags, "0")
				}
			}
			configMap[key] = flags
		case "enable_schedule":
			configMap[key] = value == "true" || value == "1"
		case "schedule_interval":
			var interval int
			_, _ = fmt.Sscanf(value, "%d", &interval) // Ignore error, use default value
			configMap[key] = interval
		case "manual_node_position":
			var pos int
			_, _ = fmt.Sscanf(value, "%d", &pos)
			configMap[key] = pos
		default:
			configMap[key] = value
		}
	}

	if urlsConfig != nil && strings.TrimSpace(urlsConfig.Value) != "" {
		urls := strings.Split(urlsConfig.Value, "\n")
		filtered := make([]string, 0)
		for _, url := range urls {
			if s := strings.TrimSpace(url); s != "" {
				filtered = append(filtered, s)
			}
		}
		configMap["urls"] = filtered
	}

	// url_filter_flags 与 urls 对齐：旧配置没有 flags 时默认全 "1"（启用过滤，保持原行为）
	urlsList, _ := configMap["urls"].([]string)
	flagsList, _ := configMap["url_filter_flags"].([]string)
	if len(flagsList) < len(urlsList) {
		aligned := make([]string, len(urlsList))
		for i := range urlsList {
			if i < len(flagsList) && flagsList[i] == "1" {
				aligned[i] = "1"
			} else if i < len(flagsList) {
				aligned[i] = "0"
			} else {
				aligned[i] = "1" // 缺省启用过滤
			}
		}
		configMap["url_filter_flags"] = aligned
	}

	for key, defaultValue := range defaultConfig {
		if _, exists := configMap[key]; !exists {
			configMap[key] = defaultValue
		}
	}

	utils.SuccessResponse(c, http.StatusOK, "", configMap)
}

func GetConfigUpdateLogs(c *gin.Context) {
	limit := 100
	if limitStr := c.Query("limit"); limitStr != "" {
		_, _ = fmt.Sscanf(limitStr, "%d", &limit) // Ignore error, use default value
	}
	service := config_update.NewConfigUpdateService()
	utils.SuccessResponse(c, http.StatusOK, "", service.GetLogs(limit))
}

func ClearConfigUpdateLogs(c *gin.Context) {
	service := config_update.NewConfigUpdateService()
	if err := service.ClearLogs(); err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "清理失败", err)
		return
	}
	utils.CreateAuditLogSimple(c, "clear_config_update_logs", "config_update", 0, "管理员操作: 清理配置更新日志")
	utils.SuccessResponse(c, http.StatusOK, "日志已清理", nil)
}

// formatConfigValue 将任意类型转换为字符串存储格式
func formatConfigValue(value interface{}) string {
	switch v := value.(type) {
	case string:
		return v
	case []interface{}:
		urls := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && s != "" {
				urls = append(urls, s)
			}
		}
		return strings.Join(urls, "\n")
	case bool:
		if v {
			return "true"
		}
		return "false"
	case float64:
		return fmt.Sprintf("%.0f", v)
	default:
		j, _ := json.Marshal(v)
		return string(j)
	}
}

func UpdateConfigUpdateConfig(c *gin.Context) {
	var req map[string]interface{}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "参数错误", err)
		return
	}

	db := database.GetDB()

	// 特殊处理 urls 字段，并在 urls 变化时清理旧的采集节点
	if urlsValue, ok := req["urls"]; ok {
		newUrlsStr := formatConfigValue(urlsValue)
		req["urls"] = newUrlsStr

		// 读取旧的 urls 配置
		var oldConfig models.SystemConfig
		if err := db.Where("key = ? AND category = ?", "urls", "config_update").First(&oldConfig).Error; err == nil {
			oldUrlsStr := oldConfig.Value
			if oldUrlsStr != newUrlsStr {
				// urls 发生了变化，清理所有非手动节点（采集节点）
				res := db.Where("is_manual = ?", false).Delete(&models.Node{})
				if res.Error == nil && res.RowsAffected > 0 {
					log.Printf("订阅源配置变更，已清理 %d 个旧采集节点", res.RowsAffected)
					clearNodeCaches()
				}
			}
		}
	}

	// 批量查出已有的配置
	keys := make([]string, 0, len(req))
	for key := range req {
		keys = append(keys, key)
	}
	var existingConfigs []models.SystemConfig
	db.Where("key IN ? AND category = ?", keys, "config_update").Find(&existingConfigs)
	configMap := make(map[string]*models.SystemConfig)
	for i := range existingConfigs {
		configMap[existingConfigs[i].Key] = &existingConfigs[i]
	}

	for key, value := range req {
		valueStr := formatConfigValue(value)

		if config, ok := configMap[key]; ok {
			config.Value = valueStr
			if err := db.Save(config).Error; err != nil {
				utils.ErrorResponse(c, http.StatusInternalServerError, fmt.Sprintf("更新配置 %s 失败", key), err)
				return
			}
		} else {
			config := models.SystemConfig{
				Key:      key,
				Value:    valueStr,
				Category: "config_update",
				Type:     "config_update",
			}
			if err := db.Create(&config).Error; err != nil {
				utils.ErrorResponse(c, http.StatusInternalServerError, fmt.Sprintf("保存配置 %s 失败", key), err)
				return
			}
		}
	}
	// 如果 manual_node_position 有变化，立即更新手动节点的 order_index
	if posValue, ok := req["manual_node_position"]; ok {
		var pos int
		switch v := posValue.(type) {
		case float64:
			pos = int(v)
		case string:
			pos, _ = strconv.Atoi(v)
		}
		if pos >= 0 {
			orderIndex := pos*10000 - 5000
			if pos == 0 {
				orderIndex = -500
			}
			db.Model(&models.Node{}).Where("is_manual = ?", true).Update("order_index", orderIndex)
			clearNodeCaches()
		}
	}

	utils.CreateAuditLogSimple(c, "update_config_update_config", "config_update", 0, "管理员操作: 更新配置更新设置")

	// 订阅源 URL 体检：非 http(s) 的条目（例如把「节点名」误填成订阅源）每次采集都会白跑一轮重试
	// 并刷一条 ERROR 日志。这里在保存时就把问题点名报出来（不阻断保存），避免长期无人察觉。
	warnings := validateSubscriptionSourceURLs(req["urls"])
	if len(warnings) > 0 {
		for _, w := range warnings {
			log.Printf("[config-update] 订阅源配置告警: %s", w)
		}
		utils.SuccessResponse(c, http.StatusOK, "配置保存成功（有订阅源格式告警，见 warnings）", gin.H{
			"warnings": warnings,
		})
		return
	}
	utils.SuccessResponse(c, http.StatusOK, "配置保存成功", nil)
}

// validateSubscriptionSourceURLs 校验订阅源列表里的每一条是否像 http(s) URL。
// 只告警不阻断：历史配置里可能已有脏数据，不该因此让管理员保存不了别的设置。
func validateSubscriptionSourceURLs(raw interface{}) []string {
	str, _ := raw.(string)
	if strings.TrimSpace(str) == "" {
		return nil
	}
	var warnings []string
	for i, line := range strings.Split(str, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "http://") && !strings.HasPrefix(line, "https://") {
			shown := line
			if len(shown) > 60 {
				shown = shown[:60] + "…"
			}
			warnings = append(warnings, fmt.Sprintf(
				"第 %d 条订阅源不是 http/https 链接：%q（该条目每次采集都会失败并刷 ERROR 日志，建议删除）", i+1, shown))
		}
	}
	return warnings
}

func StartConfigUpdate(c *gin.Context) {
	service := config_update.NewConfigUpdateService()
	go func() {
		if err := service.RunUpdateTask(); err != nil {
			log.Printf("start config update task failed: %v", err)
		}
	}()
	utils.CreateAuditLogSimple(c, "start_config_update", "config_update", 0, "管理员操作: 启动配置更新任务")
	utils.SuccessResponse(c, http.StatusOK, "配置更新任务已启动", nil)
}

func StopConfigUpdate(c *gin.Context) {
	service := config_update.NewConfigUpdateService()
	if !service.StopTask() {
		// 之前这里无条件回「停止指令已发送」，实际什么都没停：误导管理员以为任务已中止。
		utils.SuccessResponse(c, http.StatusOK, "当前没有正在运行的配置更新任务", gin.H{"stopped": false})
		return
	}
	utils.CreateAuditLogSimple(c, "stop_config_update", "config_update", 0, "管理员操作: 停止配置更新任务")
	utils.SuccessResponse(c, http.StatusOK, "已请求停止，任务将在当前阶段结束后退出", gin.H{"stopped": true})
}

func TestConfigUpdate(c *gin.Context) {
	service := config_update.NewConfigUpdateService()
	go func() {
		if err := service.RunUpdateTask(); err != nil {
			log.Printf("test config update task failed: %v", err)
		}
	}()
	utils.SuccessResponse(c, http.StatusOK, "测试任务已启动", nil)
}

// StreamConfigUpdateLogs SSE 实时推送配置更新日志
func StreamConfigUpdateLogs(c *gin.Context) {
	// 设置 SSE 响应头
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("Access-Control-Allow-Origin", "*")

	service := config_update.NewConfigUpdateService()

	// 创建客户端通道
	clientChan := make(chan []byte, 100)

	// 注册客户端
	service.GetSSEManager().AddClient(clientChan)
	defer service.GetSSEManager().RemoveClient(clientChan)

	// 先发送历史日志
	historyLogs := service.GetSSEManager().GetHistoryLogs()
	for _, log := range historyLogs {
		data, err := json.Marshal(log)
		if err != nil {
			continue
		}
		c.SSEvent("message", string(data))
		c.Writer.Flush()
	}

	// 持续推送新日志
	notify := c.Request.Context().Done()
	for {
		select {
		case <-notify:
			// 客户端断开连接
			return
		case data := <-clientChan:
			// 发送日志数据
			c.SSEvent("message", string(data))
			c.Writer.Flush()
		}
	}
}
