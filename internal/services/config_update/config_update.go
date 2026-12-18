package config_update

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cboard-go/internal/core/database"
	"cboard-go/internal/models"
	"cboard-go/internal/services/device"
	"cboard-go/internal/utils"

	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
)

type SubscriptionStatus int

const (
	StatusNormal SubscriptionStatus = iota
	StatusExpired
	StatusInactive
	StatusAccountAbnormal
	StatusDeviceOverLimit
	StatusOldAddress
	StatusNotFound
	StatusSystemError
)

const (
	configCategory   = "config_update"
	configKeyLogs    = "config_update_logs"
	configKeyLastUpd = "config_update_last_update"
)

type subscriptionRequestProfile struct {
	Name      string
	UserAgent string
	Accept    string
}

var subscriptionRequestProfiles = []subscriptionRequestProfile{
	{Name: "v2rayN", UserAgent: "v2rayN/6.23", Accept: "*/*"},
	{Name: "Clash", UserAgent: "clash-verge/v1.7.7", Accept: "*/*"},
	{Name: "curl", UserAgent: "curl/8.0.1", Accept: "*/*"},
	{Name: "browser", UserAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36", Accept: "*/*"},
}

// 将15个单独的正则合并为一个，极大提高匹配性能
var nodeLinkPattern = regexp.MustCompile(`(?i)(?:^|\s)((?:vmess|vless|trojan|ssr?|hysteria2?|hy2|tuic|naive(?:\+https)?|anytls|socks5?|https?|wg)://[^\s]+)`)

// supportedClashTypes 生成 Clash 配置时允许输出的协议类型。
// 必须与 node_validate.go 的 mihomoSupportedNodeTypes 白名单保持一致：
// 两侧不一致会导致"解析层放行、生成层静默丢弃"的黑洞。
var supportedClashTypes = map[string]bool{
	"vmess": true, "vless": true, "trojan": true, "ss": true, "ssr": true,
	"hysteria": true, "hysteria2": true, "tuic": true, "anytls": true,
	"socks": true, "socks5": true, "http": true, "wireguard": true, "direct": true,
	"snell": true, "ssh": true, "mieru": true,
}

type SubscriptionContext struct {
	User           models.User
	Subscription   models.Subscription
	Proxies        []*ProxyNode
	Status         SubscriptionStatus
	ResetRecord    *models.SubscriptionReset
	CurrentDevices int
	DeviceLimit    int
	// IsMoneyFlyClient 本次请求是否来自**自研客户端 MoneyFly**。
	// 用途：设备数超限时的处置要区分客户端 ——
	//   自研客户端：软限制（仍给完整节点 + 一条提示，客户端据此引导升级设备）
	//   第三方客户端：硬限制（只给错误节点，连不上）
	IsMoneyFlyClient bool
}

type ConfigUpdateService struct {
	db           *gorm.DB
	isRunning    bool
	runningMutex sync.Mutex
	// stopCh 管理员「停止任务」信号：任务体在检查点读取，关闭即退出。
	// nil 表示没有运行中的任务。
	stopCh chan struct{}
	// configRefreshedAt 上次同步系统配置的时间：NewConfigUpdateService 每个订阅请求都会调，
	// 不加节流就是每请求 3 次 system_configs 查询。
	configRefreshedAt time.Time
	siteURL           string
	supportQQ         string
	// deviceLimitSoft 设备数超限时是否走"软限制"（**默认 false = 硬限制**）：
	// false = 硬限制（默认）：超限设备只拿到错误节点，连不上 —— 用户明确要求
	//         "上限 5 台时第 6 台才拒绝"，所以默认必须是硬的；
	// true  = 软限制：仍然返回完整可用节点 + 顶部提示节点，仅对**自研客户端**生效
	//         （第三方客户端没有升级引导入口，放行等于限制失效）。
	// 取值：system_configs (category=device, key=limit_mode)，值为 "soft" 时开启软限制。
	deviceLimitSoft bool
	// deviceLimitModeLoaded 是否已从配置加载过该开关。
	// 未加载时按**软限制**处理（新默认），避免某条生成路径漏调 refreshSystemConfig()
	// 就悄悄退回"超限即断服务"的旧行为。
	deviceLimitModeLoaded bool
	configMutex           sync.RWMutex
	regionMatcher         *RegionMatcher
	parserPool            *ParserPool
	sseManager            *SSEManager
	logBuffer             []map[string]interface{}
	logMutex              sync.RWMutex
	// Clash 模板缓存
	tplCache   []byte
	tplPath    string
	tplModTime time.Time
	tplMutex   sync.RWMutex
}

type nodeWithOrder struct {
	node        *ProxyNode
	orderIndex  int
	sourceIndex int
}

type importStats struct {
	Created int
	Updated int
	Removed int
	Skipped int
	// Preserved 因"所属采集源本轮无产出"而保守保留、未按上游消失清理的节点数。
	// 见 staleDeletionPlan：源下载失败不能等价于它的节点被上游删除。
	Preserved int
}

type updateStats struct {
	parseFailed   int
	duplicates    int
	invalidLinks  int
	missingSource int
	filtered      int
	// invalidNodes 解析成功但不通过第一层校验（白名单/必填字段/cipher 等）而丢弃的节点数。
	// 与 parseFailed（采集/解析失败，按原重试逻辑）严格区分。
	invalidNodes int
	// aliveSources 本轮**确有产出**（下载成功且拿到链接）的采集源 index 集合，
	// 1-based，与 nodeWithOrder.sourceIndex 同域。只有这类源才允许在入库阶段
	// 判定"其节点已从上游消失"并删除（见 staleDeletionPlan）。
	aliveSources map[int]bool
}

// 【核心修复】：使用单例模式，保障轮询、SSE流、后台任务使用的是同一个内存实例
var (
	globalService *ConfigUpdateService
	serviceOnce   sync.Once
)

func NewConfigUpdateService() *ConfigUpdateService {
	serviceOnce.Do(func() {
		globalService = &ConfigUpdateService{
			db:         database.GetDB(),
			parserPool: NewParserPool(10),
			sseManager: NewSSEManager(),
			logBuffer:  make([]map[string]interface{}, 0, MaxHistoryLogs),
		}

		// 启动时仅加载一次历史日志，提升极速体验
		var logConfig models.SystemConfig
		if err := globalService.db.Where("key = ?", configKeyLogs).First(&logConfig).Error; err == nil && logConfig.Value != "" {
			var logs []map[string]interface{}
			if err := json.Unmarshal([]byte(logConfig.Value), &logs); err == nil {
				if len(logs) > MaxHistoryLogs {
					logs = logs[len(logs)-MaxHistoryLogs:]
				}
				globalService.logBuffer = logs
			}
		}

		regionConfig, err := LoadRegionConfig()
		if err != nil && utils.AppLogger != nil {
			utils.AppLogger.Warn("地区配置加载失败: %v，将使用空配置", err)
		}

		if regionConfig != nil && (len(regionConfig.RegionMap) > 0 || len(regionConfig.ServerMap) > 0) {
			globalService.regionMatcher = NewRegionMatcher(regionConfig.RegionMap, regionConfig.ServerMap)
			if utils.AppLogger != nil {
				utils.AppLogger.Info("地区配置加载成功: region_map=%d, server_map=%d", len(regionConfig.RegionMap), len(regionConfig.ServerMap))
			}
		} else {
			globalService.regionMatcher = NewRegionMatcher(make(map[string]string), make(map[string]string))
		}
	})

	globalService.refreshSystemConfigIfStale()
	return globalService
}

// systemConfigTTL 系统配置在内存里的最短复用时间（后台改配置 30 秒内生效）。
const systemConfigTTL = 30 * time.Second

// refreshSystemConfigIfStale 距上次同步超过 TTL 才真正查库。
func (s *ConfigUpdateService) refreshSystemConfigIfStale() {
	s.configMutex.RLock()
	fresh := !s.configRefreshedAt.IsZero() && time.Since(s.configRefreshedAt) < systemConfigTTL
	s.configMutex.RUnlock()
	if fresh {
		return
	}
	s.refreshSystemConfig()
}

func (s *ConfigUpdateService) refreshSystemConfig() {
	domain := utils.GetDomainFromDB(s.db)
	var qqConfig models.SystemConfig
	err := s.db.Where("key = ? AND category = ?", "support_qq", "general").First(&qqConfig).Error

	s.configMutex.Lock()
	defer s.configMutex.Unlock()

	if domain != "" {
		s.siteURL = utils.FormatDomainURL(domain)
	} else {
		s.siteURL = "请在系统设置中配置域名"
	}

	if err == nil && qqConfig.Value != "" {
		s.supportQQ = strings.TrimSpace(qqConfig.Value)
	} else {
		s.supportQQ = ""
	}

	// 设备数超限的处理方式：**默认硬限制**（超限只给错误节点）。
	// 只有显式配置 limit_mode=soft 时才启用"软限制"（仍可连 + 提示，且仅自研客户端）。
	s.deviceLimitSoft = false
	var limitMode models.SystemConfig
	if err := s.db.Where("key = ? AND category = ?", "limit_mode", "device").First(&limitMode).Error; err == nil {
		s.deviceLimitSoft = strings.TrimSpace(strings.ToLower(limitMode.Value)) == "soft"
	}
	s.deviceLimitModeLoaded = true
	s.configRefreshedAt = time.Now()
}

// getProtocolFilter reads allowed protocols for a subscription type from DB.
// filterType: "clash_protocols" or "universal_protocols"
func (s *ConfigUpdateService) getProtocolFilter(filterType string) map[string]bool {
	var cfg models.SystemConfig
	err := s.db.Where("category = ? AND key = ?", "protocol_filter", filterType).First(&cfg).Error
	if err != nil || cfg.Value == "" {
		return nil // nil means no filter, allow all
	}
	var protocols []string
	if json.Unmarshal([]byte(cfg.Value), &protocols) != nil {
		return nil
	}
	m := make(map[string]bool, len(protocols))
	for _, p := range protocols {
		m[p] = true
	}
	return m
}

// filterProxiesByProtocol filters proxies based on allowed protocol set.
// If allowed is nil, all proxies pass through.
func (s *ConfigUpdateService) filterProxiesByProtocol(proxies []*ProxyNode, allowed map[string]bool) []*ProxyNode {
	if allowed == nil {
		return proxies
	}
	var result []*ProxyNode
	for _, p := range proxies {
		if allowed[p.Type] {
			result = append(result, p)
		}
	}
	return result
}

func (s *ConfigUpdateService) filterProxiesByExcludedProtocols(proxies []*ProxyNode, excluded map[string]bool) []*ProxyNode {
	if len(excluded) == 0 {
		return proxies
	}
	var result []*ProxyNode
	for _, p := range proxies {
		if !excluded[p.Type] {
			result = append(result, p)
		}
	}
	return result
}

func (s *ConfigUpdateService) IsRunning() bool {
	s.runningMutex.Lock()
	defer s.runningMutex.Unlock()
	return s.isRunning
}

// StopTask 请求停止正在运行的更新任务。返回 false 表示当前没有任务在跑。
// 任务是分阶段执行的（拉取 → 解析 → 入库），这里只置停止信号，
// 任务体在下一个检查点退出 —— 不会打断正在写库的事务。
func (s *ConfigUpdateService) StopTask() bool {
	s.runningMutex.Lock()
	defer s.runningMutex.Unlock()
	if !s.isRunning || s.stopCh == nil {
		return false
	}
	close(s.stopCh)
	s.stopCh = nil
	return true
}

// stopped 读取停止信号（无任务时恒为 false）。
func (s *ConfigUpdateService) stopped() bool {
	s.runningMutex.Lock()
	ch := s.stopCh
	running := s.isRunning
	s.runningMutex.Unlock()
	if !running || ch == nil {
		return false
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func (s *ConfigUpdateService) GetStatus() map[string]interface{} {
	var lastUpdate string
	var config models.SystemConfig
	if err := s.db.Where("key = ?", configKeyLastUpd).First(&config).Error; err == nil {
		lastUpdate = config.Value
	}
	return map[string]interface{}{"is_running": s.IsRunning(), "last_update": lastUpdate, "next_update": ""}
}

// 获取 SSE 管理器，供外部 API 订阅流式日志
func (s *ConfigUpdateService) GetSSEManager() *SSEManager {
	return s.sseManager
}

// 高频无缝轮询：直接读内存 Buffer
func (s *ConfigUpdateService) GetLogs(limit int) []map[string]interface{} {
	s.logMutex.RLock()
	defer s.logMutex.RUnlock()

	logs := make([]map[string]interface{}, len(s.logBuffer))
	copy(logs, s.logBuffer)

	if len(logs) > limit {
		return logs[len(logs)-limit:]
	}
	return logs
}

func (s *ConfigUpdateService) ClearLogs() error {
	s.logMutex.Lock()
	s.logBuffer = make([]map[string]interface{}, 0, MaxHistoryLogs)
	s.logMutex.Unlock()

	if s.sseManager != nil {
		s.sseManager.ClearHistory()
	}
	var config models.SystemConfig
	if err := s.db.Where("key = ?", configKeyLogs).First(&config).Error; err != nil {
		return s.saveLogConfig("[]")
	}
	config.Value = "[]"
	return s.db.Save(&config).Error
}

// --- 日志格式化与输出 ---
func (s *ConfigUpdateService) infof(format string, args ...any) {
	s.log("INFO", fmt.Sprintf(format, args...))
}
func (s *ConfigUpdateService) errorf(format string, args ...any) {
	s.log("ERROR", fmt.Sprintf(format, args...))
}
func (s *ConfigUpdateService) warnf(format string, args ...any) {
	s.log("WARN", fmt.Sprintf(format, args...))
}
func (s *ConfigUpdateService) successf(format string, args ...any) {
	s.log("SUCCESS", fmt.Sprintf(format, args...))
}

func (s *ConfigUpdateService) log(level, message string) {
	now := utils.GetBeijingTime().Format("2006-01-02 15:04:05")
	entry := map[string]interface{}{"timestamp": now, "time": now, "level": level, "message": message}

	s.logMutex.Lock()
	s.logBuffer = append(s.logBuffer, entry)
	if len(s.logBuffer) > MaxHistoryLogs {
		s.logBuffer = s.logBuffer[len(s.logBuffer)-MaxHistoryLogs:]
	}
	s.logMutex.Unlock()

	if s.sseManager != nil {
		s.sseManager.Broadcast(entry) // 直接推送给前端SSE长连接
	}
	if utils.AppLogger != nil {
		if level == "ERROR" {
			utils.AppLogger.Error("%s", message)
		} else {
			utils.AppLogger.Info("%s", message)
		}
	}
}

func (s *ConfigUpdateService) flushLogsToDB() error {
	s.logMutex.RLock()
	if len(s.logBuffer) == 0 {
		s.logMutex.RUnlock()
		return nil
	}
	logs := make([]map[string]interface{}, len(s.logBuffer))
	copy(logs, s.logBuffer)
	s.logMutex.RUnlock()

	logsJSON, err := json.Marshal(logs)
	if err != nil {
		return err
	}

	var config models.SystemConfig
	if err = s.db.Where("key = ?", configKeyLogs).First(&config).Error; err != nil {
		return s.saveLogConfig(string(logsJSON))
	}
	config.Value = string(logsJSON)
	return s.db.Save(&config).Error
}

func (s *ConfigUpdateService) saveLogConfig(value string) error {
	return s.db.Create(&models.SystemConfig{
		Key: configKeyLogs, Value: value, Type: "json", Category: configCategory,
		DisplayName: "配置更新日志", Description: "配置更新任务日志",
	}).Error
}

func (s *ConfigUpdateService) GetConfig() (map[string]interface{}, error) { return s.getConfig() }

// 【跑马灯效果引擎】增加协程和微小延迟，制造流式动态加载终端体验
func (s *ConfigUpdateService) RunUpdateTask() error {
	s.runningMutex.Lock()
	if s.isRunning {
		s.runningMutex.Unlock()
		return fmt.Errorf("任务已在运行中")
	}

	config, err := s.getConfig()
	if err != nil {
		s.runningMutex.Unlock()
		s.errorf("获取配置失败: %v", err)
		return err
	}

	urls, _ := config["urls"].([]string)
	if len(urls) == 0 {
		s.runningMutex.Unlock()
		s.errorf("未配置节点源URL，无法启动")
		return fmt.Errorf("未配置节点源URL")
	}

	s.isRunning = true
	s.stopCh = make(chan struct{})
	s.runningMutex.Unlock()

	// 完全脱离主线程异步跑，响应API秒回成功
	go func() {
		defer func() {
			if r := recover(); r != nil {
				s.errorf("任务发生严重崩溃: %v", r)
			}
			s.runningMutex.Lock()
			s.isRunning = false
			s.runningMutex.Unlock()
			s.flushLogsToDB()
		}()

		s.logSeparator()
		s.infof("🚀 开始执行配置更新任务 (节点源: %d 个)", len(urls))
		if s.stopped() {
			s.warnf("⏹ 任务已被管理员停止")
			return
		}
		time.Sleep(300 * time.Millisecond) // 制造动态加载感

		nodes, err := s.FetchNodesFromURLs(urls)
		if err != nil {
			s.errorf("❌ 获取节点失败中止: %v", err)
			return
		}
		if len(nodes) == 0 {
			s.warnf("⚠️ 未获取到任何有效节点链接，任务中止")
			return
		}

		if s.stopped() {
			s.warnf("⏹ 任务已被管理员停止（解析前）")
			return
		}
		s.infof("✅ 成功提取 %d 个订阅节点链接，准备并行解析", len(nodes))
		time.Sleep(300 * time.Millisecond)

		filterKeywords := s.extractFilterKeywords(config)
		// 每个订阅源是否启用关键词过滤（与 urls 一一对应；缺省全启用，保持原行为）
		urlFilterFlags := s.extractURLFilterFlags(config, len(urls))
		nodesWithOrder, stats := s.processFetchedNodes(urls, nodes, filterKeywords, urlFilterFlags)

		time.Sleep(300 * time.Millisecond)
		s.logUpdateStats(stats, len(nodesWithOrder))

		time.Sleep(400 * time.Millisecond)

		// 事务保护：增量导入新节点 + 清理已消失节点，避免中间崩溃导致节点全空。
		// 注意：这里不再"先整表删除再重建"——那会让所有采集节点每次同步都换 ID，
		// 健康检查的结果会全部落到已删除的行上（详见 importNodesToDatabaseWithOrderTx 内注释）。
		if s.stopped() {
			s.warnf("⏹ 任务已被管理员停止（入库前）")
			return
		}
		var importResult importStats
		txErr := s.db.Transaction(func(tx *gorm.DB) error {
			importResult = s.importNodesToDatabaseWithOrderTx(tx, nodesWithOrder, stats.aliveSources, len(urls))
			return nil
		})
		if txErr != nil {
			s.errorf("❌ 数据库事务失败: %v", txErr)
			return
		}
		s.updateLastUpdateTime()

		// 根据 manual_node_position 更新手动节点的 order_index
		// manual_node_position 表示手动节点在URL列表中的位置（0=最前，N=第N个订阅源之后）
		// 订阅源的 orderIndex = urlIndex * 10000 + idx
		// 手动节点放在 position * 10000 - 5000 的位置，确保在对应订阅源之间
		manualPos := -1
		if pos, ok := config["manual_node_position"].(int); ok {
			manualPos = pos
		}
		if manualPos >= 0 {
			manualOrderIndex := manualPos*10000 - 5000
			if manualPos == 0 {
				manualOrderIndex = -500
			}
			s.db.Model(&models.Node{}).Where("is_manual = ?", true).
				Update("order_index", manualOrderIndex)
		}

		time.Sleep(300 * time.Millisecond)
		s.successf("📊 入库完成 => 新增: %d | 更新: %d | 移除: %d | 手动跳过: %d | 保守保留: %d", importResult.Created, importResult.Updated, importResult.Removed, importResult.Skipped, importResult.Preserved)

		s.clearAllCaches()

		// 节点集合已变化：后台预热内核自检缓存，让后续订阅请求直接命中缓存，
		// 不会因为内核自检而变慢（详见 config_selfcheck.go）。
		s.PrewarmKernelSelfCheck()

		// 校验日志表保留期：只增不减会无限膨胀（每次同步/每个格式都可能写入），
		// 保留最近 maxNodeValidationLogs 条，其余按 id 删除。
		s.pruneNodeValidationLogs(s.nodeValidationLogKeep())

		time.Sleep(200 * time.Millisecond)
		s.logSeparator()
		s.successf("🎉 配置更新任务已圆满完成！")
	}()

	return nil
}

func (s *ConfigUpdateService) clearAllCaches() {
	cache := &CacheService{}
	_ = cache.ClearSystemNodesCache()
	_ = cache.ClearAllSubscriptionCache()
	s.infof("🧹 缓存清理完毕 (节点/系统/订阅缓存已重置)")
}

func (s *ConfigUpdateService) extractFilterKeywords(config map[string]interface{}) []string {
	if kw, ok := config["filter_keywords"].([]string); ok {
		return kw
	}
	if kwStr, ok := config["filter_keywords"].(string); ok && kwStr != "" {
		return s.splitAndTrim(kwStr)
	}
	return nil
}

// extractURLFilterFlags 解析每个订阅源的过滤开关（与 urls 一一对应）。
// 返回 []bool：true=该订阅源启用关键词过滤；false=不过滤。
// 兼容旧配置：flags 缺失或长度不足时按 true（启用过滤）补齐，保持原行为。
func (s *ConfigUpdateService) extractURLFilterFlags(config map[string]interface{}, urlCount int) []bool {
	flags := make([]bool, urlCount)
	for i := range flags {
		flags[i] = true // 默认启用过滤
	}
	if urlCount == 0 {
		return flags
	}
	if raw, ok := config["url_filter_flags"].([]string); ok {
		for i, v := range raw {
			if i >= urlCount {
				break
			}
			flags[i] = strings.TrimSpace(v) == "1"
		}
		return flags
	}
	if raw, ok := config["url_filter_flags"].(string); ok {
		lines := strings.Split(raw, "\n")
		for i, line := range lines {
			if i >= urlCount {
				break
			}
			flags[i] = strings.TrimSpace(line) == "1"
		}
	}
	return flags
}

func (s *ConfigUpdateService) logUpdateStats(stats updateStats, success int) {
	if stats.parseFailed > 0 {
		s.warnf("⚠️ 节点解析失败: %d 个 (格式错误/不兼容)", stats.parseFailed)
	}
	if stats.filtered > 0 {
		s.warnf("🛑 被关键词过滤: %d 个", stats.filtered)
	}
	if stats.duplicates > 0 {
		s.infof("♻️ 自动去重跳过: %d 个", stats.duplicates)
	}
	if stats.invalidNodes > 0 {
		s.warnf("🚫 校验不合法已丢弃: %d 个（详情见 node_validation_logs 表 / 后台接口）", stats.invalidNodes)
	}
	s.successf("✨ 最终成功解析并等待入库节点数: %d 个", success)
}

func (s *ConfigUpdateService) processFetchedNodes(urls []string, nodes []map[string]interface{}, filterKeywords []string, urlFilterFlags []bool) ([]nodeWithOrder, updateStats) {
	// 校验事件攒起来一次性落库：此前每个节点单独 INSERT 一次，
	// 上千节点的订阅一轮同步就是上千条单行写。
	var validationEvents []NodeValidationEvent
	defer func() {
		if len(validationEvents) > 0 {
			RecordNodeValidationEvents(s.db, validationEvents)
		}
	}()
	var nodesWithOrder []nodeWithOrder
	stats := updateStats{}
	stats.aliveSources = make(map[int]bool)
	seenKeys, usedNames := make(map[string]bool), make(map[string]bool)
	nodesByURL := make(map[string][]map[string]interface{})

	for _, n := range nodes {
		if u, _ := n["source_url"].(string); u != "" {
			nodesByURL[u] = append(nodesByURL[u], n)
		} else {
			stats.missingSource++
		}
	}

	for urlIndex, url := range urls {
		urlNodes := nodesByURL[url]
		if len(urlNodes) == 0 {
			// 该源本轮零产出（下载失败/404/限流等）。记入 aliveSources 之外的源，
			// 其原有节点在入库阶段会被保守保留，不会被误判为"上游已消失"。
			continue
		}
		stats.aliveSources[urlIndex+1] = true

		// 该订阅源是否启用关键词过滤（勾选=启用；不勾选=不过滤，保留全部节点）
		urlFilter := len(filterKeywords) > 0
		if urlIndex < len(urlFilterFlags) && !urlFilterFlags[urlIndex] {
			urlFilter = false
		}
		if !urlFilter && len(filterKeywords) > 0 {
			s.infof("🔓 订阅源 [%d/%d] 未启用关键词过滤，保留全部节点", urlIndex+1, len(urls))
		}

		s.infof("⏳ 开始处理订阅源 [%d/%d]: 包含 %d 个链接", urlIndex+1, len(urls), len(urlNodes))
		time.Sleep(200 * time.Millisecond) // 跑马灯加载节奏

		var links []string
		for _, n := range urlNodes {
			if link, ok := n["url"].(string); ok {
				links = append(links, link)
			} else {
				stats.invalidLinks++
			}
		}

		results := s.parserPool.ParseLinks(links)
		counts := struct{ Processed, Failed, Filtered, Duplicate, Invalid int }{}

		for idx, result := range results {
			if seenKeys[result.Link] {
				stats.duplicates++
				counts.Duplicate++
				continue
			}
			seenKeys[result.Link] = true

			if result.Err != nil || result.Node == nil {
				// 「采集失败」与「节点不合法」严格分开：
				// 已知内核不支持的协议（naive 等）单独记录并丢弃，不计入解析失败口径。
				if scheme := knownUnsupportedScheme(result.Link); scheme != "" {
					stats.invalidNodes++
					counts.Invalid++
					ev := NodeValidationEvent{
						Event:    models.NodeValidationDroppedAtIngest,
						Source:   url,
						NodeName: linkDisplayName(result.Link),
						NodeType: scheme,
						Reason:   ReasonUnsupportedType + ": mihomo 不支持 " + scheme + " 协议，保留它会让整份配置失效",
					}
					logNodeValidationEvent(ev)
					validationEvents = append(validationEvents, ev)
					continue
				}
				stats.parseFailed++
				counts.Failed++
				continue
			}

			// 仅当该订阅源启用过滤时应用关键词过滤
			if urlFilter {
				if filtered, _ := s.isNodeFiltered(result.Node, filterKeywords); filtered {
					stats.filtered++
					counts.Filtered++
					continue
				}
			}

			// ===== 第一层防御：协议白名单 + 必填字段 + 取值白名单校验 =====
			// 可安全修正的问题（如 ss 2022 密钥被 URL 编码污染）先就地修正；
			// 其余不合法节点在「入库之前」丢弃并落库原因，绝不进入配置生成。
			if corrected, detail := NormalizeNodeName(result.Node); corrected {
				ev := NewNodeValidationEvent(models.NodeValidationCorrectedAtIngest, url, result.Node, ReasonNameSanitized, detail)
				logNodeValidationEvent(ev)
				validationEvents = append(validationEvents, ev)
				s.warnf("🔧 已净化节点名: %s", detail)
			}
			if corrected, detail := NormalizeSS2022Key(result.Node); corrected {
				ev := NewNodeValidationEvent(models.NodeValidationCorrectedAtIngest, url, result.Node, ReasonCredentialURLDecoded, detail)
				logNodeValidationEvent(ev)
				validationEvents = append(validationEvents, ev)
				s.warnf("🔧 已修正节点密钥编码: %s (%s)", result.Node.Name, detail)
			}
			if verr := ValidateProxyNode(result.Node); verr != nil {
				stats.invalidNodes++
				counts.Invalid++
				ve, ok := verr.(*NodeValidationError)
				if !ok {
					ve = &NodeValidationError{Code: ReasonKernelInvalid, Detail: verr.Error()}
				}
				ev := NewNodeValidationEvent(models.NodeValidationDroppedAtIngest, url, result.Node, ve.Code, ve.Detail)
				logNodeValidationEvent(ev)
				validationEvents = append(validationEvents, ev)
				continue
			}

			counts.Processed++
			result.Node.Name = s.ensureUniqueName(result.Node.Name, usedNames)
			usedNames[result.Node.Name] = true
			nodesWithOrder = append(nodesWithOrder, nodeWithOrder{node: result.Node, orderIndex: urlIndex*10000 + idx, sourceIndex: urlIndex + 1})

			// 长列表的内部跑马灯状态提示
			if counts.Processed > 0 && counts.Processed%50 == 0 {
				s.infof("   ⠼ 正在深度解析... 已验证提取 %d 个有效节点", counts.Processed)
				time.Sleep(100 * time.Millisecond)
			}
		}

		time.Sleep(200 * time.Millisecond)
		s.successf("✔️ 订阅源 [%d/%d] 校验完成 -> 成功: %d, 过滤: %d, 非法丢弃: %d, 重复/失败: %d", urlIndex+1, len(urls), counts.Processed, counts.Filtered, counts.Invalid, counts.Duplicate+counts.Failed)
	}
	return nodesWithOrder, stats
}

func (s *ConfigUpdateService) isNodeFiltered(node *ProxyNode, keywords []string) (bool, string) {
	nameL, serverL := strings.ToLower(node.Name), strings.ToLower(node.Server)
	for _, kw := range keywords {
		if kwL := strings.ToLower(strings.TrimSpace(kw)); kwL != "" && (strings.Contains(nameL, kwL) || strings.Contains(serverL, kwL)) {
			return true, kw
		}
	}
	return false, ""
}

func (s *ConfigUpdateService) ensureUniqueName(name string, used map[string]bool) string {
	if !used[name] {
		return name
	}
	for i := 1; ; i++ {
		if newName := fmt.Sprintf("%s-%d", name, i); !used[newName] {
			return newName
		}
	}
}

func (s *ConfigUpdateService) getConfig() (map[string]interface{}, error) {
	var configs []models.SystemConfig
	if err := s.db.Where("category = ?", configCategory).Find(&configs).Error; err != nil {
		return nil, err
	}

	res := map[string]interface{}{
		"urls": []string{}, "filter_keywords": []string{}, "url_filter_flags": []string{},
		"enable_schedule": false, "schedule_interval": 3600,
		"manual_node_position": -1,
	}
	for _, c := range configs {
		switch c.Key {
		case "urls", "filter_keywords":
			res[c.Key] = s.splitAndTrim(c.Value)
		case "url_filter_flags":
			// 按行解析 1/0；非 1 视为 0
			var flags []string
			for _, line := range s.splitAndTrim(c.Value) {
				if line == "1" {
					flags = append(flags, "1")
				} else {
					flags = append(flags, "0")
				}
			}
			res[c.Key] = flags
		case "enable_schedule":
			res[c.Key] = c.Value == "true" || c.Value == "1"
		case "schedule_interval", "manual_node_position":
			if val, err := strconv.Atoi(c.Value); err == nil {
				res[c.Key] = val
			}
		default:
			res[c.Key] = c.Value
		}
	}
	return res, nil
}

func (s *ConfigUpdateService) splitAndTrim(value string) []string {
	var res []string
	for _, line := range strings.Split(value, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			res = append(res, trimmed)
		}
	}
	return res
}

func (s *ConfigUpdateService) updateLastUpdateTime() {
	now := utils.GetBeijingTime().Format("2006-01-02 15:04:05")
	var cfg models.SystemConfig
	if err := s.db.Where("key = ?", configKeyLastUpd).First(&cfg).Error; err != nil {
		s.db.Create(&models.SystemConfig{Key: configKeyLastUpd, Value: now, Type: "string", Category: configCategory, DisplayName: "最后更新", Description: ""})
	} else {
		cfg.Value = now
		s.db.Save(&cfg)
	}
}

func (s *ConfigUpdateService) FetchNodesFromURLs(urls []string) ([]map[string]interface{}, error) {
	var allNodes []map[string]interface{}
	client := &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{MaxIdleConns: 10, IdleConnTimeout: 30 * time.Second}}

	for i, urlStr := range urls {
		s.infof("🌐 正在连接订阅源 [%d/%d]...", i+1, len(urls))
		time.Sleep(200 * time.Millisecond) // 制造动态加载感

		content, err := s.fetchURLContent(client, urlStr)
		if err != nil {
			s.errorf("❌ 节点源 [%d] 下载失败: %v", i+1, err)
			continue
		}

		decoded := TryDecodeNodeList(string(content))
		nodeLinks := s.extractNodeLinks(decoded)
		s.logNodeTypeStats(i+1, nodeLinks)
		time.Sleep(150 * time.Millisecond) // 制造动态加载感

		for _, link := range nodeLinks {
			allNodes = append(allNodes, map[string]interface{}{"url": link, "source_url": urlStr})
		}
	}
	return allNodes, nil
}

func (s *ConfigUpdateService) fetchURLContent(client *http.Client, rawURL string) ([]byte, error) {
	maxRetries, delay := 3, 2*time.Second
	var lastErr error
	for i := 1; i <= maxRetries; i++ {
		for _, profile := range subscriptionRequestProfiles {
			req, err := http.NewRequest("GET", rawURL, nil)
			if err != nil {
				return nil, err
			}
			req.Header.Set("User-Agent", profile.UserAgent)
			req.Header.Set("Accept", profile.Accept)
			if strings.Contains(rawURL, "gist.githubusercontent.com") {
				req.Header.Set("Connection", "close")
			}

			resp, err := client.Do(req)
			if err != nil {
				lastErr = err
				continue
			}
			body, readErr := func() ([]byte, error) {
				defer resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					return nil, fmt.Errorf("%s profile status %d", profile.Name, resp.StatusCode)
				}
				return io.ReadAll(io.LimitReader(resp.Body, 10*1024*1024))
			}()
			if readErr == nil {
				if profile.Name != subscriptionRequestProfiles[0].Name {
					s.infof("✓ 节点源使用 %s 请求头下载成功", profile.Name)
				}
				return body, nil
			}
			lastErr = readErr
		}
		if i < maxRetries {
			s.warnf("⚠️ 节点源连接异常 (尝试 %d/%d): %v，%v 后重试...", i, maxRetries, lastErr, delay)
			time.Sleep(delay)
			delay *= 2
		}
	}
	if lastErr != nil {
		return nil, fmt.Errorf("达到最大重试次数: %w", lastErr)
	}
	return nil, fmt.Errorf("达到最大重试次数")
}

func (s *ConfigUpdateService) logNodeTypeStats(index int, nodeLinks []string) {
	tc := make(map[string]int)
	for _, l := range nodeLinks {
		protocol := strings.Split(l, ":")[0]
		tc[protocol]++
	}

	// 按常见协议顺序输出，确保显示清晰
	protocols := []string{"vmess", "vless", "trojan", "ss", "ssr", "hysteria", "hysteria2", "tuic", "naive", "socks5", "http", "https"}
	var parts []string
	totalCounted := 0

	for _, proto := range protocols {
		if count, ok := tc[proto]; ok && count > 0 {
			parts = append(parts, fmt.Sprintf("%s: %d", proto, count))
			totalCounted += count
		}
	}

	// 添加其他未知协议
	for t, c := range tc {
		found := false
		for _, proto := range protocols {
			if t == proto {
				found = true
				break
			}
		}
		if !found {
			parts = append(parts, fmt.Sprintf("%s: %d", t, c))
			totalCounted += c
		}
	}

	s.successf("✔️ 节点源 [%d] 下载解析完成: 共提取 %d 个节点 (%s)", index, len(nodeLinks), strings.Join(parts, ", "))

	// 如果统计数量不匹配，输出警告
	if totalCounted != len(nodeLinks) {
		s.warnf("⚠️  节点统计异常: 统计 %d 个，实际 %d 个", totalCounted, len(nodeLinks))
	}
}

// parseJSONNodeListAPI 解析形如 {"code":200,"data":[{"vmessLink":"...","listAll":[{"vmessLink":"..."}]}]} 的 JSON API 响应
func (s *ConfigUpdateService) parseJSONNodeListAPI(content string) []string {
	var resp struct {
		Code int `json:"code"`
		Data []struct {
			VmessLink string `json:"vmessLink"`
			ListAll   []struct {
				VmessLink string `json:"vmessLink"`
			} `json:"listAll"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(content), &resp); err != nil || resp.Code != 200 || len(resp.Data) == 0 {
		return nil
	}
	seen := make(map[string]bool)
	var links []string
	add := func(l string) {
		l = strings.TrimSpace(l)
		if l != "" && !seen[l] {
			seen[l] = true
			links = append(links, l)
		}
	}
	for _, item := range resp.Data {
		add(item.VmessLink)
		for _, sub := range item.ListAll {
			add(sub.VmessLink)
		}
	}
	if len(links) > 0 {
		s.log("INFO", fmt.Sprintf("✓ 检测到 JSON API 格式，提取 %d 个节点", len(links)))
	}
	return links
}

func (s *ConfigUpdateService) extractNodeLinks(content string) []string {
	if jsonLinks := s.parseJSONNodeListAPI(content); len(jsonLinks) > 0 {
		return jsonLinks
	}
	if yamlLinks := s.parseClashYAML(content); len(yamlLinks) > 0 {
		return yamlLinks
	}

	var links, invalidLinks []string
	matched := make([]bool, len(content))

	prefixes := []string{"vmess://", "vless://", "trojan://", "ss://", "ssr://", "hysteria://", "hysteria2://", "hy2://", "tuic://", "naive+https://", "naive://", "anytls://", "socks5://", "socks://", "http://", "https://", "wg://"}
	start := 0
	for {
		idx := strings.Index(content[start:], "vmess://")
		if idx == -1 {
			break
		}
		start += idx
		if matched[start] {
			start++
			continue
		}

		end := start + 8
		seenPadding := false
	scanLoop:
		for end < len(content) {
			for _, p := range prefixes {
				if strings.HasPrefix(content[end:], p) {
					break scanLoop
				}
			}
			ch := content[end]
			if ch == '#' {
				for end++; end < len(content) && content[end] > ' '; end++ {
				}
				break
			}
			if ch <= ' ' {
				if seenPadding {
					break
				}
				end++
				continue
			}
			if (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '+' || ch == '/' || ch == '-' || ch == '_' || ch == '=' {
				if ch == '=' {
					seenPadding = true
				}
				end++
				continue
			}
			break
		}

		if end > start+8 {
			isOverlapped := false
			for i := start; i < end; i++ {
				if matched[i] {
					isOverlapped = true
					break
				}
			}
			if !isOverlapped {
				for i := start; i < end; i++ {
					matched[i] = true
				}
				matchStr := content[start:end]
				if s.isValidNodeLink(matchStr) {
					links = append(links, matchStr)
				}
			}
		}
		start = end
	}

	for _, match := range nodeLinkPattern.FindAllStringSubmatchIndex(content, -1) {
		start, end := match[2], match[3]
		if matched[start] || (strings.HasPrefix(content[start:end], "ss://") && start >= 3 && content[start-3:start] == "vme") {
			continue
		}
		isOverlapped := false
		for i := start; i < end; i++ {
			if matched[i] {
				isOverlapped = true
				break
			}
		}
		if isOverlapped {
			continue
		}
		for i := start; i < end; i++ {
			matched[i] = true
		}
		matchStr := content[start:end]
		if s.isValidNodeLink(matchStr) {
			links = append(links, matchStr)
		} else {
			invalidLinks = append(invalidLinks, matchStr)
		}
	}

	uniqueLinks := s.uniqueLinks(links)

	// 添加详细的节点提取日志（调试模式）
	if len(uniqueLinks) > 0 {
		s.log("DEBUG", fmt.Sprintf("📋 提取节点详情（共 %d 个）:", len(uniqueLinks)))
		protocolCount := make(map[string]int)
		for i, link := range uniqueLinks {
			protocol := strings.Split(link, ":")[0]
			protocolCount[protocol]++

			// 只显示前10个节点的详情，避免日志过长
			if i < 10 {
				preview := link
				if len(link) > 100 {
					preview = link[:100] + "..."
				}
				s.log("DEBUG", fmt.Sprintf("  %d. [%s] %s", i+1, strings.ToUpper(protocol), preview))
			}
		}
		if len(uniqueLinks) > 10 {
			s.log("DEBUG", fmt.Sprintf("  ... 还有 %d 个节点未显示", len(uniqueLinks)-10))
		}

		// 显示协议统计
		var protocolStats []string
		for proto, count := range protocolCount {
			protocolStats = append(protocolStats, fmt.Sprintf("%s:%d", proto, count))
		}
		s.log("DEBUG", fmt.Sprintf("📊 协议统计: %s", strings.Join(protocolStats, ", ")))
	}

	return uniqueLinks
}

func (s *ConfigUpdateService) uniqueLinks(links []string) []string {
	m := make(map[string]bool)
	var res []string
	for _, l := range links {
		if !m[l] {
			m[l] = true
			res = append(res, l)
		}
	}
	return res
}

func (s *ConfigUpdateService) isValidNodeLink(link string) bool {
	link = strings.TrimSpace(link)
	parts := strings.SplitN(link, ":", 2)
	if len(parts) != 2 {
		return false
	}
	scheme, body := parts[0], strings.Split(link, "#")[0]

	switch scheme {
	case "ss":
		return strings.Contains(body, "@") && strings.Contains(strings.Split(strings.Split(body, "@")[1], "?")[0], ":")
	case "vmess", "vless", "ssr":
		return len(strings.Split(strings.TrimPrefix(body, scheme+"://"), "?")[0]) >= 10
	case "socks", "socks5":
		if strings.Contains(body, "@") {
			return true
		}
		// GOST Base64 format: socks://Base64==?remarks=...&gost=...
		trimmed := strings.TrimPrefix(body, scheme+"://")
		base64Part := strings.SplitN(trimmed, "?", 2)[0]
		if decoded, err := DecodeBase64(base64Part); err == nil && strings.Contains(decoded, "@") {
			return true
		}
		return false
	case "trojan", "tuic", "naive+https", "http", "https":
		return strings.Contains(body, "@")
	case "hysteria", "hysteria2", "hy2":
		return strings.Contains(body, ":")
	default:
		return true
	}
}

func (s *ConfigUpdateService) resolveRegion(name, server string) string {
	if s.regionMatcher != nil {
		return s.regionMatcher.MatchRegion(name, server)
	}
	return "未知"
}

func (s *ConfigUpdateService) generateNodeKey(nodeType string, name string, config *string) string {
	if config == nil || *config == "" {
		return fmt.Sprintf("%s:%s", nodeType, name)
	}
	var p ProxyNode
	if err := json.Unmarshal([]byte(*config), &p); err == nil {
		return s.generateNodeKeyFromProxy(&p)
	}
	return fmt.Sprintf("%s:%s", nodeType, name)
}

func (s *ConfigUpdateService) generateNodeKeyFromProxy(p *ProxyNode) string {
	key := fmt.Sprintf("%s:%s:%d:%s", p.Type, p.Server, p.Port, p.Name)
	if p.UUID != "" {
		return key + ":" + p.UUID
	} else if p.Password != "" {
		return key + ":" + p.Password
	}
	return key
}

// staleDeletionPlan 计算"上游已消失"清理计划：返回可安全删除的节点 id 与保守保留的节点数。
//
// 关键语义（防误删）：只有当节点所属的采集源**本轮确有产出**（下载成功并拿到链接）时，
// 才能认定该节点"已从上游消失"。源本轮零产出（404/超时/限流等下载失败）时一律保守保留，
// 否则一次源故障就等价于把该源的全部节点当"上游已删除"整批删掉——
// 这不是"上游删了节点"，而是"我们没拿到数据"。
// 现网源 14（repo-sync/zibvpn_nodes.txt）长期返回 404，旧逻辑下它的节点每轮都被删除。
//
// 例外：SourceIndex 超出当前源列表长度（源已被管理员从配置中移除）的节点允许删除。
func staleDeletionPlan(existing map[string]*models.Node, seen map[string]bool, aliveSources map[int]bool, totalSources int) ([]uint, int) {
	var del []uint
	preserved := 0
	for key, exist := range existing {
		if exist == nil || seen[key] {
			continue
		}
		if !aliveSources[exist.SourceIndex] && exist.SourceIndex <= totalSources {
			preserved++
			continue
		}
		del = append(del, exist.ID)
	}
	return del, preserved
}

func (s *ConfigUpdateService) importNodesToDatabaseWithOrderTx(db *gorm.DB, nodes []nodeWithOrder, aliveSources map[int]bool, totalSources int) importStats {
	var stats importStats
	seenKeys := make(map[string]bool)

	var existing []models.Node
	db.Where("is_manual = ?", false).Find(&existing)
	existingMap := make(map[string]*models.Node)
	var duplicateExistingIDs []uint
	for i := range existing {
		key := s.generateNodeKey(existing[i].Type, existing[i].Name, existing[i].Config)
		if _, ok := existingMap[key]; ok {
			duplicateExistingIDs = append(duplicateExistingIDs, existing[i].ID)
			continue
		}
		existingMap[key] = &existing[i]
	}
	if len(duplicateExistingIDs) > 0 {
		if err := db.Where("id IN ?", duplicateExistingIDs).Delete(&models.Node{}).Error; err != nil {
			s.warnf("清理重复采集节点失败: %v", err)
		} else {
			stats.Skipped += len(duplicateExistingIDs)
		}
	}

	// 预加载所有手动节点的 type+name 用于去重检查
	var manualNodes []models.Node
	db.Where("is_manual = ?", true).Select("type", "name").Find(&manualNodes)
	manualKeys := make(map[string]bool)
	for _, mn := range manualNodes {
		manualKeys[mn.Type+":"+mn.Name] = true
	}

	var newNodes []models.Node
	// 已存在节点的更新先攒起来，循环结束后在一个事务里执行：
	// 此前每个节点一次 Updates（= 一次自动提交事务），一轮同步 500~2000 个节点就是
	// 同样数量的 fsync；包进单事务后写盘次数从 N 降到 1。
	type pendingNodeUpdate struct {
		id      uint
		updates map[string]interface{}
	}
	var pendingUpdates []pendingNodeUpdate

	for _, item := range nodes {
		item.node.Name = utils.TruncateRunes(item.node.Name, 100)
		cfgJSON, _ := json.Marshal(item.node)
		cfgStr := string(cfgJSON)
		key := s.generateNodeKeyFromProxy(item.node)

		if seenKeys[key] {
			stats.Skipped++
			continue
		}
		seenKeys[key] = true
		region := s.resolveRegion(item.node.Name, item.node.Server)

		if exist := existingMap[key]; exist != nil {
			// 只更新采集侧负责的字段。status / is_active / latency / last_test 由节点健康检查维护：
			// 旧实现用 db.Save(exist) 整行回写，既硬编码把 status 置回 "online"、is_active 置回 true，
			// 又把同步开始时读到的旧延迟/测试时间一起写回，结果是每次节点更新（默认每小时一次）
			// 都会抹掉健康检查的结论，节点列表长期全是"在线 0ms"，
			// "自动屏蔽失效节点"开关也随之形同虚设。
			updates := map[string]interface{}{
				"config":       cfgStr,
				"name":         item.node.Name,
				"region":       region,
				"order_index":  item.orderIndex,
				"source_index": item.sourceIndex,
				"is_manual":    false,
			}
			pendingUpdates = append(pendingUpdates, pendingNodeUpdate{id: exist.ID, updates: updates})
		} else {
			if manualKeys[item.node.Type+":"+item.node.Name] {
				stats.Skipped++
				continue
			}
			newNodes = append(newNodes, models.Node{
				Name: item.node.Name, Type: item.node.Type, Status: "online", IsActive: true, IsManual: false,
				Config: &cfgStr, Region: region, OrderIndex: item.orderIndex, SourceIndex: item.sourceIndex,
			})
		}
	}

	if len(pendingUpdates) > 0 {
		if err := db.Transaction(func(tx *gorm.DB) error {
			for _, pu := range pendingUpdates {
				if err := tx.Model(&models.Node{}).Where("id = ?", pu.id).Updates(pu.updates).Error; err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			s.warnf("批量更新采集节点失败: %v (本批 %d 个节点未更新)", err, len(pendingUpdates))
		} else {
			stats.Updated = len(pendingUpdates)
		}
	}

	if len(newNodes) > 0 {
		if err := db.CreateInBatches(newNodes, 100).Error; err != nil {
			// 不再静默吞错：写入失败必须记录，否则采集节点"看起来成功"实际未入库
			s.warnf("批量写入采集节点失败: %v (本批次 %d 个节点未入库)", err, len(newNodes))
		} else {
			stats.Created = len(newNodes)
		}
	}

	// 上游已消失的节点：只删除本次同步未再出现的采集节点。
	// 旧实现是「整表删除 + 全量重建」，所有节点每次都换 ID：
	// 健康检查刚写入的 status/latency/last_test 落在被删掉的行上，
	// 于是节点列表长期显示"在线 0ms"、auto_disable_timeout 形同虚设；
	// 同时节点 ID 每小时变化，任何按 ID 记录的数据都会变成孤儿。
	staleIDs, preserved := staleDeletionPlan(existingMap, seenKeys, aliveSources, totalSources)
	stats.Preserved = preserved
	if preserved > 0 {
		s.warnf("⚠️ %d 个采集节点所属的采集源本轮无产出（下载失败或该源已不可用），已保守保留不删除，避免把『没拿到数据』误判成『上游删了节点』", preserved)
	}
	if len(staleIDs) > 0 {
		if err := db.Where("id IN ?", staleIDs).Delete(&models.Node{}).Error; err != nil {
			s.warnf("清理上游已消失的采集节点失败: %v（本批 %d 个未清理）", err, len(staleIDs))
		} else {
			stats.Removed = len(staleIDs)
		}
	}

	return stats
}

func (s *ConfigUpdateService) GetSubscriptionContext(token, clientIP, userAgent string, mfHeaders ...map[string]string) *SubscriptionContext {
	// mfHeaders 为可选参数（自研客户端的 X-MF-* 头）。变长参数是为了不破坏既有调用点，
	// 但**公开订阅路径必须传**：设备数限制要用它做"这台设备是否已在名单里"的判断。
	var headers map[string]string
	if len(mfHeaders) > 0 {
		headers = mfHeaders[0]
	}
	ctx := &SubscriptionContext{Status: StatusNotFound}
	var sub models.Subscription

	if err := s.db.Where("subscription_url = ?", token).First(&sub).Error; err != nil {
		var reset models.SubscriptionReset
		if s.db.Where("old_subscription_url = ?", token).First(&reset).Error == nil {
			ctx.Status, ctx.ResetRecord = StatusOldAddress, &reset
		}
		return ctx
	}

	ctx.Subscription = sub
	var user models.User
	if err := s.db.First(&user, sub.UserID).Error; err != nil {
		return ctx
	}
	ctx.User = user

	if !user.IsActive {
		ctx.Status = StatusAccountAbnormal
		return ctx
	}
	if !sub.IsActive || sub.Status != "active" {
		ctx.Status = StatusInactive
		return ctx
	}

	proxies, _ := s.fetchProxiesForUser(user, sub)
	ctx.Proxies = proxies

	if len(ctx.Proxies) == 0 && !sub.ExpireTime.IsZero() && sub.ExpireTime.Before(utils.GetBeijingTime()) {
		ctx.Status = StatusExpired
		return ctx
	}

	// 识别是否自研客户端：优先看它上报的稳定设备 ID（X-MF-Device-Id），
	// 再兜底看 UA 里的 MoneyFly 标识（老版本客户端可能还没带该头）。
	ctx.IsMoneyFlyClient = isMoneyFlyRequest(userAgent, headers)

	now := utils.GetBeijingTime()
	hasSpecialExpire := user.SpecialNodeExpiresAt.Valid
	specialActive := hasSpecialExpire && utils.ToBeijingTime(user.SpecialNodeExpiresAt.Time).After(now)

	// 设置了专线到期时间且未过期 或 开启了不限制设备 → 跳过设备数量限制
	if !specialActive && !user.SpecialNodeUnlimitedDevices {
		// 用在线设备数判定「设备超限」：换网络产生的历史行不该把用户挡在门外
		// 超限判定用「在线设备数」（换网络产生的历史行不该把用户挡在门外）；
		// 但下发给用户看的「设备: x/y」要用**已绑定设备总数**，否则老设备不在线时
		// 用户会看到 x 比实际少（如已有 2 台离线 + 1 台新设备，显示 1/5 而不是 3/5）。
		onlineDevices, _ := device.CountOnlineDevices(s.db, sub.ID)
		activeDevices, _ := device.CountActiveDevices(s.db, sub.ID)
		ctx.CurrentDevices, ctx.DeviceLimit = int(activeDevices), sub.DeviceLimit

		// 设备数上限 0 = **拒绝**（不是"不限制"）：只下发错误节点，
		// 客户端拿到「设备数量超限」提示，无法连接任何节点。
		// 这是管理员的显式手段，用于彻底停掉某条订阅的设备使用。
		if sub.DeviceLimit == 0 {
			ctx.Status = StatusDeviceOverLimit
			return ctx
		}

		if sub.DeviceLimit > 0 && int(onlineDevices) >= sub.DeviceLimit {
			// 用带请求头的查找：客户端上报了稳定设备 ID（X-MF-Device-Id）时按 ID 判断，
			// 否则退化为 UA/指纹（与原行为一致）。
			//
			// 历史缺陷：这里原先调用不带 headers 的 FindExistingDevice，只按 UA 匹配 ——
			// 自研客户端各台设备 UA 完全相同，于是"第 8 台"也会被当成已存在的老设备放行，
			// 而第三方客户端（UA 各不相同）却会被拦。同一套限制在两客户端类型上表现不一致。
			// 现在统一：谁超限谁被拦。
			_, exists, err := device.NewDeviceManager().FindExistingDeviceWithHeaders(sub.ID, userAgent, clientIP, headers)
			if err != nil || !exists {
				ctx.Status = StatusDeviceOverLimit
				return ctx
			}
		}
	}

	ctx.Status = StatusNormal
	return ctx
}

func (s *ConfigUpdateService) fetchProxiesForUser(user models.User, sub models.Subscription) ([]*ProxyNode, error) {
	var proxies []*ProxyNode
	processed := make(map[string]bool)
	now := utils.GetBeijingTime()

	subExpired := !sub.ExpireTime.IsZero() && sub.ExpireTime.Before(now)
	hasSpecialExpire := user.SpecialNodeExpiresAt.Valid
	specialExpired := hasSpecialExpire && utils.ToBeijingTime(user.SpecialNodeExpiresAt.Time).Before(now)

	useCustomNodes := user.SpecialNodeSubscriptionType == "special_only" || user.SpecialNodeSubscriptionType == "both"
	if useCustomNodes {
		// 专线到期判断：设置了专线时间则用专线时间，否则跟随订阅到期
		customExpired := specialExpired || (!hasSpecialExpire && subExpired)
		s.appendCustomNodes(user.ID, now, customExpired, &proxies, processed)
	}

	// normal: 只下发普通线路；both: 普通线路 + 专线；special_only: 只下发专线。
	specialOnly := user.SpecialNodeSubscriptionType == "special_only"
	if !specialOnly && !subExpired {
		s.appendSystemNodes(&proxies, processed)
	}
	return proxies, nil
}

func (s *ConfigUpdateService) appendCustomNodes(userID uint, now time.Time, isGlobalExpired bool, proxies *[]*ProxyNode, processed map[string]bool) {
	var nodes []models.CustomNode
	s.db.Joins("JOIN user_custom_nodes ON user_custom_nodes.custom_node_id = custom_nodes.id").
		Where("user_custom_nodes.user_id = ? AND custom_nodes.is_active = ?", userID, true).Find(&nodes)

	for _, cn := range nodes {
		if cn.Status == "timeout" || (cn.ExpireTime != nil && utils.ToBeijingTime(*cn.ExpireTime).Before(now)) || (cn.FollowUserExpire && isGlobalExpired) {
			continue
		}
		var proxy ProxyNode
		if json.Unmarshal([]byte(cn.Config), &proxy) == nil {
			proxy.Name = cn.DisplayName
			if proxy.Name == "" {
				proxy.Name = "专线-" + cn.Name
			}
			key := fmt.Sprintf("%s:%s:%d:%s", proxy.Type, proxy.Server, proxy.Port, proxy.Name)
			if !processed[key] {
				processed[key] = true
				*proxies = append(*proxies, &proxy)
			}
		}
	}
}

// autoDisableTimeoutEnabled 读取「自动屏蔽失效节点」开关（system_configs category=node_health，
// 与 node_health.UpdateNodeStatus 用的是同一个开关，缺省开启）。
func autoDisableTimeoutEnabled(db *gorm.DB) bool {
	var cfg models.SystemConfig
	if err := db.Where("key = ? AND category = ?", "auto_disable_timeout", "node_health").First(&cfg).Error; err == nil {
		return cfg.Value != "false" && cfg.Value != "0"
	}
	return true
}

func (s *ConfigUpdateService) appendSystemNodes(proxies *[]*ProxyNode, processed map[string]bool) {
	cache := &CacheService{}
	nodesGen := cache.SystemNodesGeneration()
	if cached, ok := cache.GetSystemNodesCache(); ok {
		for _, n := range cached {
			if key := fmt.Sprintf("%s:%s:%d:%s", n.Type, n.Server, n.Port, n.Name); !processed[key] {
				processed[key] = true
				*proxies = append(*proxies, n)
			}
		}
		return
	}

	var nodes []models.Node
	// status='timeout' 的节点是否二次排除，跟随「自动屏蔽失效节点」开关（node_health.auto_disable_timeout）：
	// 开关关闭 = 探测结果不用于隐藏节点（2026-09-21 业务决定：服务端 TCP 探测会误判，
	// 节点屏蔽了机房 IP 时用户其实可用）。开启时保留原有的双重排除。
	if autoDisableTimeoutEnabled(s.db) {
		s.db.Where("is_active = ? AND status != ?", true, "timeout").Order("order_index ASC, created_at ASC").Find(&nodes)
	} else {
		s.db.Where("is_active = ?", true).Order("order_index ASC, created_at ASC").Find(&nodes)
	}
	var sysNodes []*ProxyNode

	for _, n := range nodes {
		if n.Config == nil || *n.Config == "" {
			continue
		}
		var p ProxyNode
		if json.Unmarshal([]byte(*n.Config), &p) == nil {
			p.Name = n.Name
			if key := fmt.Sprintf("%s:%s:%d:%s", p.Type, p.Server, p.Port, p.Name); !processed[key] {
				processed[key] = true
				*proxies = append(*proxies, &p)
				sysNodes = append(sysNodes, &p)
			}
		}
	}
	if len(sysNodes) > 0 {
		if err := cache.SetSystemNodesCacheIfUnchanged(sysNodes, nodesGen); err != nil {
			log.Printf("write system nodes cache failed: %v", err)
		}
	}
}

func (s *ConfigUpdateService) calculateCacheTTL(sub *models.Subscription) time.Duration {
	if !sub.ExpireTime.IsZero() {
		if utils.GetBeijingTime().After(sub.ExpireTime) {
			return 0
		}
		if sub.ExpireTime.Sub(utils.GetBeijingTime()) < 24*time.Hour {
			return time.Minute
		}
	}
	return 10 * time.Minute
}

// renderLinksPayload 把节点渲染成 base64 链接列表（通用 / Shadowrocket / v2rayN 共用）。
//
// 面板提示节点（📢官网 / ⏰到期 / 📱设备 / 💬客服）必须一起下发：base64 链接格式是
// 扫码订阅（sub:// + universal_url）以及 v2rayN/小火箭的默认路径，此前这里跳过提示节点，
// 导致「扫码或复制通用链接订阅后，客户端里最前面几个提示节点不见了」（Clash 等格式却正常）。
// 校验层（format_verify.go 的 isPlaceholderInfoNode 分支）本就放行这类占位节点，无需预剔。
func (s *ConfigUpdateService) renderLinksPayload(nodes []*ProxyNode, useSSRFormat bool) string {
	var links []string
	for _, n := range nodes {
		link := s.nodeToLink(n)
		if useSSRFormat && n.Type == "ssr" {
			link = s.nodeToSSRLink(n)
		}
		if link != "" {
			links = append(links, link)
		}
	}
	return base64.StdEncoding.EncodeToString([]byte(strings.Join(links, "\n")))
}

func (s *ConfigUpdateService) GenerateClashConfig(token, clientIP, userAgent string, mfHeaders ...map[string]string) (string, error) {
	config, _, err := s.GenerateClashConfigWithContext(token, clientIP, userAgent, mfHeaders...)
	return config, err
}

// GenerateClashConfigWithContext 同上，但把生成过程中的订阅上下文一并返回。
//
// 调用方（订阅接口）还需要用 ctx 生成 HTTP 头里的订阅名（到期时间）。此前它会在
// 生成完后再调一次 GetSubscriptionContext —— 那次调用会把「查订阅 + 查用户 + 自定义节点
// JOIN + 活跃设备统计 + 设备探测」整套再跑一遍（5~8 条查询），只为拼一个 header 字符串。
// 缓存命中时 ctx 为 nil，调用方按需回退。
func (s *ConfigUpdateService) GenerateClashConfigWithContext(token, clientIP, userAgent string, mfHeaders ...map[string]string) (string, *SubscriptionContext, error) {
	cache := &CacheService{}
	if cached, ok := cache.GetSubscriptionConfigCache(token, "clash"); ok {
		return cached, nil, nil
	}
	// 代际必须在查库/生成之前取：若期间管理员改了节点或清过缓存，
	// 这次生成的旧配置会被 SetSubscriptionConfigCacheIfUnchanged 丢弃，不会写回缓存。
	cacheGen := cache.SubscriptionConfigGeneration(token, "clash")

	ctx := s.GetSubscriptionContext(token, clientIP, userAgent, mfHeaders...)
	var nodes []*ProxyNode
	// 系统配置（域名/QQ/软硬限制）按 30s TTL 复用：此前每个订阅请求都无条件查 3 条 system_configs
	s.refreshSystemConfigIfStale()
	nodes = s.buildSubscriptionNodes(ctx)

	// 按站长要求（2026-12-15）：不做任何客户端版本检测，也不套用协议白名单，
	// 所有客户端一律下发全部节点（下方 buildVerifiedPayload 仍会做格式结构校验兜底）。
	filtered := nodes
	// 内核自检（第二层）+ 纯结构校验（悬空引用/空分组/字段缺失），两者都不依赖客户端
	renderClash := func(ns []*ProxyNode) string {
		if ctx.Status == StatusNormal {
			return s.buildSelfCheckedClashConfig(ns, ctx, token)
		}
		return s.generateClashYAML(ns, ctx)
	}
	rc := s.buildVerifiedPayload(FmtClash, filtered, renderClash, token)
	config := rc.Payload
	if ctx.Status == StatusNormal {
		if ttl := s.calculateCacheTTL(&ctx.Subscription); ttl > 0 {
			// 同步写（带代际校验），不再 `go` 异步：
			// 异步写回会在"清缓存之后"把清理前生成的旧配置重新塞回去（套餐曾踩过同样的问题）。
			if err := cache.SetSubscriptionConfigCacheIfUnchanged(token, "clash", config, ttl, cacheGen); err != nil {
				log.Printf("write clash config cache failed: %v", err)
			}
		}
	}
	return config, ctx, nil
}

func (s *ConfigUpdateService) GenerateUniversalConfig(token, clientIP, userAgent, format string, mfHeaders ...map[string]string) (string, error) {
	config, _, err := s.GenerateUniversalConfigWithContext(token, clientIP, userAgent, format, mfHeaders...)
	return config, err
}

// GenerateUniversalConfigWithContext 同 GenerateUniversalConfig，附带订阅上下文（见上）
func (s *ConfigUpdateService) GenerateUniversalConfigWithContext(token, clientIP, userAgent, format string, mfHeaders ...map[string]string) (string, *SubscriptionContext, error) {
	cache, cacheFormat := &CacheService{}, "base64"
	if format == "ssr" {
		cacheFormat = "ssr"
	}
	// 这里曾按 UA 里的 "v2rayn" 使用独立缓存 key（`_v2rayn`），因为旧实现会为 v2rayN
	// 过滤掉 socks 节点。该前提已证实为**错误**（v2rayN 支持 socks/socks5），过滤已移除，
	// 两个 UA 的产物完全相同，因此独立缓存 key 也一并去掉，避免留下"v2rayN 内容特殊"的误导。
	if cached, ok := cache.GetSubscriptionConfigCache(token, cacheFormat); ok {
		return cached, nil, nil
	}
	cacheGen := cache.SubscriptionConfigGeneration(token, cacheFormat)

	ctx := s.GetSubscriptionContext(token, clientIP, userAgent, mfHeaders...)
	var nodes []*ProxyNode
	s.refreshSystemConfigIfStale()
	nodes = s.buildSubscriptionNodes(ctx)

	// 按站长要求（2026-12-15）：不做客户端版本检测、不套用协议白名单，全部节点下发。

	// 【已删除】"v2rayN 不支持 socks 节点，自动过滤" 是错误假设：v2rayN 支持 socks/socks5
	// （Xray/v2ray-core 的 socks outbound 是标准协议，v2rayN 也支持导入 socks:// 分享链接）。
	// 原先这段过滤会让 v2rayN 用户平白少掉 socks 节点，已按运维确认移除。

	useSSRFormat := format == "ssr"
	rv := s.buildVerifiedPayload(FmtLinksBase64, nodes, func(ns []*ProxyNode) string {
		return s.renderLinksPayload(ns, useSSRFormat)
	}, token)
	config := rv.Payload
	if ctx.Status == StatusNormal {
		if ttl := s.calculateCacheTTL(&ctx.Subscription); ttl > 0 {
			if err := cache.SetSubscriptionConfigCacheIfUnchanged(token, cacheFormat, config, ttl, cacheGen); err != nil {
				log.Printf("write %s config cache failed: %v", cacheFormat, err)
			}
		}
	}
	return config, ctx, nil
}

func (s *ConfigUpdateService) loadTemplateFile(path string) []byte {
	info, err := os.Stat(path)
	if err != nil {
		return nil
	}
	modTime := info.ModTime()

	s.tplMutex.RLock()
	if s.tplPath == path && s.tplModTime.Equal(modTime) && s.tplCache != nil {
		cached := s.tplCache
		s.tplMutex.RUnlock()
		return cached
	}
	s.tplMutex.RUnlock()

	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}

	s.tplMutex.Lock()
	s.tplCache = data
	s.tplPath = path
	s.tplModTime = modTime
	s.tplMutex.Unlock()
	return data
}

func (s *ConfigUpdateService) generateClashYAML(proxies []*ProxyNode, ctx *SubscriptionContext) string {
	var filtered []*ProxyNode
	var proxyNames []string
	var realProxyNames []string
	used := make(map[string]bool)

	// 深拷贝入参节点：这些指针可能来自共享缓存（GetSystemNodesCache/ParseCache），
	// 就地修改 Name/Type 会污染缓存并造成跨请求输出漂移与数据竞争
	for _, src := range proxies {
		if src == nil {
			continue
		}
		p := *src
		if p.Options != nil {
			p.Options = deepCopyOptions(src.Options)
		}

		if (p.Type == "socks" || p.Type == "socks5") && p.Network == "ws" {
			continue
		}

		if supportedClashTypes[p.Type] {
			if p.Type == "socks" {
				p.Type = "socks5"
			}
			orig, name, c := p.Name, p.Name, 1
			for used[name] {
				name = fmt.Sprintf("%s_%d", orig, c)
				c++
			}
			p.Name = name
			used[name] = true
			filtered = append(filtered, &p)
			proxyNames = append(proxyNames, name)
			if !isClashInfoNode(&p) {
				realProxyNames = append(realProxyNames, name)
			}
		}
	}

	// 统一用 GenerateSubscriptionName（含客户 ID 前缀，如「1761 ｜ 到期: 2027-11-21」），
	// 避免 Clash YAML 的 name / HTTP 文件名 / 其他格式各自拼一套名称。
	subName := s.GenerateSubscriptionName(ctx)

	tplPath := filepath.Clean(filepath.Join("uploads", "config", "temp.yaml"))
	if cfg, err := s.getConfig(); err == nil {
		if targetDir, ok := cfg["target_dir"].(string); ok && targetDir != "" {
			tplPath = filepath.Clean(filepath.Join(targetDir, "temp.yaml"))
		}
	}

	if utils.IsWithinBaseDir(".", tplPath) {
		if data := s.loadTemplateFile(tplPath); data != nil {
			var tpl map[string]interface{}
			if yaml.Unmarshal(data, &tpl) == nil {
				tpl["name"] = subName
				var proxyNodes []yaml.Node
				for _, p := range filtered {
					flowNode, err := s.nodeToYAMLFlowNode(p)
					if err != nil {
						fmt.Fprintf(os.Stderr, "nodeToYAMLFlowNode failed for node %s: %v\n", p.Name, err)
						continue
					}
					proxyNodes = append(proxyNodes, flowNode)
				}
				tpl["proxies"] = proxyNodes

				if grps, ok := tpl["proxy-groups"].([]interface{}); ok {
					s.updateProxyGroups(grps, proxyNames, realProxyNames)
					tpl["proxy-groups"] = grps
				}
				if out, err := yaml.Marshal(tpl); err == nil {
					return unescapeUnicode(string(out))
				}
			}
		}
	}
	return s.generateDefaultClashYAML(filtered, proxyNames, realProxyNames, subName)
}

func isClashInfoNode(p *ProxyNode) bool {
	return p != nil && p.Type == "ss" && p.Server == "baidu.com" && p.Port == 1234 && p.Password == "info"
}

// deepCopyOptions 深拷贝 Options map（含嵌套 map/slice），
// 防止 generateClashYAML 等处修改共享缓存节点时污染缓存。
func deepCopyOptions(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	dst := make(map[string]any, len(src))
	for k, v := range src {
		switch tv := v.(type) {
		case map[string]any:
			dst[k] = deepCopyOptions(tv)
		case map[string]string:
			m := make(map[string]string, len(tv))
			for mk, mv := range tv {
				m[mk] = mv
			}
			dst[k] = m
		case []any:
			sl := make([]any, len(tv))
			copy(sl, tv)
			dst[k] = sl
		case []string:
			sl := make([]string, len(tv))
			copy(sl, tv)
			dst[k] = sl
		default:
			dst[k] = v
		}
	}
	return dst
}

func (s *ConfigUpdateService) nodeToYAMLFlowNode(p *ProxyNode) (yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(s.nodeToYAML(p, 0)), &doc); err != nil {
		return yaml.Node{}, err
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return yaml.Node{}, fmt.Errorf("empty proxy yaml")
	}
	seq := doc.Content[0]
	if seq.Kind != yaml.SequenceNode || len(seq.Content) == 0 {
		return yaml.Node{}, fmt.Errorf("proxy yaml is not a sequence")
	}
	flowNode := *seq.Content[0]
	flowNode.Style = yaml.FlowStyle
	return flowNode, nil
}

func (s *ConfigUpdateService) updateProxyGroups(groups []interface{}, proxyNames, realProxyNames []string) {
	groupNames := make(map[string]bool)
	for _, g := range groups {
		if m, ok := g.(map[string]interface{}); ok {
			if n, ok := m["name"].(string); ok {
				groupNames[n] = true
			}
		}
	}
	for _, g := range groups {
		m, ok := g.(map[string]interface{})
		if !ok {
			continue
		}
		t, _ := m["type"].(string)
		if t == "select" || t == "url-test" || t == "fallback" || t == "load-balance" {
			var exist []string
			if old, ok := m["proxies"].([]interface{}); ok {
				for _, p := range old {
					if ps, ok := p.(string); ok && (ps == "DIRECT" || ps == "REJECT" || groupNames[ps]) {
						exist = append(exist, ps)
					}
				}
			}
			if t == "select" {
				m["proxies"] = append(exist, proxyNames...)
			} else {
				m["proxies"] = realProxyNames
			}
			// 内核硬要求：每个代理组必须有 use 或 proxies。成员为空时 mihomo 直接报
			//   proxy group[0]: 🔮 负载均衡: `use` or `proxies` missing
			// 并让**整份配置** -t 失败 → 客户端起不来（不是"少个分组"）。
			// 这在真实场景会触发：采集节点被清空（订阅源配置变更后等待下一次同步）、
			// special_only 用户没有任何自定义节点、订阅刚过期等。
			// 兜底一个内核内置、永远合法的成员 DIRECT，保证配置总能被客户端加载。
			if list, ok := m["proxies"].([]string); !ok || len(list) == 0 {
				m["proxies"] = []string{"DIRECT"}
			}
		}
	}
}

func (s *ConfigUpdateService) GenerateSubscriptionName(ctx *SubscriptionContext) string {
	// 订阅名称统一带「客户 ID」前缀，方便在客户端订阅列表里直接定位客户。
	// 用户后台/管理后台看到的订阅编号就是 subscriptions.id（如 1761）。
	idPrefix := ""
	if ctx.Subscription.ID > 0 {
		idPrefix = fmt.Sprintf("%d ｜ ", ctx.Subscription.ID)
	}
	if ctx.Status != StatusNormal {
		switch ctx.Status {
		case StatusExpired:
			return idPrefix + "订阅已过期"
		case StatusInactive:
			return idPrefix + "订阅已失效"
		case StatusAccountAbnormal:
			return idPrefix + "账户异常"
		case StatusDeviceOverLimit:
			return idPrefix + "设备超限"
		case StatusSystemError:
			return idPrefix + "系统繁忙"
		default:
			return idPrefix + "订阅异常"
		}
	}
	expireTimeStr := "无限期"
	if !ctx.Subscription.ExpireTime.IsZero() {
		expireTimeStr = utils.FormatBeijingDate(ctx.Subscription.ExpireTime)
	}
	return fmt.Sprintf("%s到期: %s", idPrefix, expireTimeStr)
}

func (s *ConfigUpdateService) generateDefaultClashYAML(proxies []*ProxyNode, proxyNames, realProxyNames []string, subName string) string {
	var b strings.Builder
	// 文件头注释：订阅名（含客户ID），方便直接打开配置文件时也能看到归属客户
	b.WriteString(fmt.Sprintf("# 订阅: %s\n", subName))
	b.WriteString(fmt.Sprintf("name: %s\nport: 7890\nsocks-port: 7891\nallow-lan: true\nmode: Rule\nlog-level: info\nexternal-controller: 127.0.0.1:9090\n\nproxies:\n", s.escapeYAMLString(subName)))

	for _, p := range proxies {
		b.WriteString(s.nodeToYAML(p, 2))
	}

	b.WriteString("\nproxy-groups:\n  - name: \"🚀 节点选择\"\n    type: select\n    proxies:\n      - \"♻️ 自动选择\"\n")
	for _, n := range realProxyNames {
		b.WriteString(fmt.Sprintf("      - %s\n", s.escapeYAMLString(n)))
	}

	b.WriteString("  - name: \"♻️ 自动选择\"\n    type: url-test\n    url: http://www.gstatic.com/generate_204\n    interval: 300\n    tolerance: 50\n    proxies:\n")
	for _, n := range proxyNames {
		b.WriteString(fmt.Sprintf("      - %s\n", s.escapeYAMLString(n)))
	}

	b.WriteString("\nrules:\n  - DOMAIN-SUFFIX,local,DIRECT\n  - IP-CIDR,127.0.0.0/8,DIRECT\n  - IP-CIDR,172.16.0.0/12,DIRECT\n  - IP-CIDR,192.168.0.0/16,DIRECT\n")
	// 国外社媒 / AI 网站强制走代理
	b.WriteString("  - DOMAIN-SUFFIX,google.com,🚀 节点选择\n  - DOMAIN-SUFFIX,googleapis.com,🚀 节点选择\n  - DOMAIN-SUFFIX,gstatic.com,🚀 节点选择\n  - DOMAIN-SUFFIX,youtube.com,🚀 节点选择\n  - DOMAIN-SUFFIX,ytimg.com,🚀 节点选择\n  - DOMAIN-SUFFIX,googlevideo.com,🚀 节点选择\n  - DOMAIN-SUFFIX,facebook.com,🚀 节点选择\n  - DOMAIN-SUFFIX,fbcdn.net,🚀 节点选择\n  - DOMAIN-SUFFIX,instagram.com,🚀 节点选择\n  - DOMAIN-SUFFIX,twitter.com,🚀 节点选择\n  - DOMAIN-SUFFIX,x.com,🚀 节点选择\n  - DOMAIN-SUFFIX,telegram.org,🚀 节点选择\n  - DOMAIN-SUFFIX,t.me,🚀 节点选择\n  - DOMAIN-SUFFIX,whatsapp.com,🚀 节点选择\n  - DOMAIN-SUFFIX,discord.com,🚀 节点选择\n  - DOMAIN-SUFFIX,tiktok.com,🚀 节点选择\n  - DOMAIN-SUFFIX,reddit.com,🚀 节点选择\n  - DOMAIN-SUFFIX,openai.com,🚀 节点选择\n  - DOMAIN-SUFFIX,chatgpt.com,🚀 节点选择\n  - DOMAIN-SUFFIX,anthropic.com,🚀 节点选择\n  - DOMAIN-SUFFIX,claude.ai,🚀 节点选择\n  - DOMAIN-SUFFIX,gemini.google.com,🚀 节点选择\n  - DOMAIN-SUFFIX,copilot.microsoft.com,🚀 节点选择\n  - DOMAIN-SUFFIX,perplexity.ai,🚀 节点选择\n  - DOMAIN-SUFFIX,grok.com,🚀 节点选择\n  - DOMAIN-SUFFIX,x.ai,🚀 节点选择\n")
	// 中国社媒 / 常用服务直连（优先于 GEOIP）
	b.WriteString("  - DOMAIN-SUFFIX,weixin.qq.com,DIRECT\n  - DOMAIN-SUFFIX,wechat.com,DIRECT\n  - DOMAIN-SUFFIX,qq.com,DIRECT\n  - DOMAIN-SUFFIX,qpic.cn,DIRECT\n  - DOMAIN-SUFFIX,weibo.com,DIRECT\n  - DOMAIN-SUFFIX,weibo.cn,DIRECT\n  - DOMAIN-SUFFIX,douyin.com,DIRECT\n  - DOMAIN-SUFFIX,iesdouyin.com,DIRECT\n  - DOMAIN-SUFFIX,toutiao.com,DIRECT\n  - DOMAIN-SUFFIX,xiaohongshu.com,DIRECT\n  - DOMAIN-SUFFIX,xhscdn.com,DIRECT\n  - DOMAIN-SUFFIX,bilibili.com,DIRECT\n  - DOMAIN-SUFFIX,bilivideo.com,DIRECT\n  - DOMAIN-SUFFIX,hdslb.com,DIRECT\n  - DOMAIN-SUFFIX,taobao.com,DIRECT\n  - DOMAIN-SUFFIX,tmall.com,DIRECT\n  - DOMAIN-SUFFIX,alicdn.com,DIRECT\n  - DOMAIN-SUFFIX,alipay.com,DIRECT\n  - DOMAIN-SUFFIX,jd.com,DIRECT\n  - DOMAIN-SUFFIX,pinduoduo.com,DIRECT\n  - DOMAIN-SUFFIX,kuaishou.com,DIRECT\n  - DOMAIN-SUFFIX,baidu.com,DIRECT\n  - DOMAIN-SUFFIX,bdstatic.com,DIRECT\n  - DOMAIN-SUFFIX,163.com,DIRECT\n  - DOMAIN-SUFFIX,126.net,DIRECT\n  - DOMAIN-SUFFIX,zhihu.com,DIRECT\n  - DOMAIN-SUFFIX,douban.com,DIRECT\n  - DOMAIN-SUFFIX,youku.com,DIRECT\n  - DOMAIN-SUFFIX,iqiyi.com,DIRECT\n  - DOMAIN-SUFFIX,tencent.com,DIRECT\n  - DOMAIN-SUFFIX,gtimg.com,DIRECT\n  - DOMAIN-SUFFIX,mi.com,DIRECT\n  - DOMAIN-SUFFIX,sohu.com,DIRECT\n  - DOMAIN-SUFFIX,ifeng.com,DIRECT\n  - DOMAIN-SUFFIX,csdn.net,DIRECT\n  - DOMAIN-SUFFIX,meituan.com,DIRECT\n  - DOMAIN-SUFFIX,ctrip.com,DIRECT\n  - DOMAIN-SUFFIX,12306.cn,DIRECT\n  - DOMAIN-SUFFIX,amap.com,DIRECT\n")
	b.WriteString("  - GEOIP,CN,DIRECT\n  - MATCH,🚀 节点选择\n")
	return b.String()
}

// buildSubscriptionNodes 统一的"状态 → 节点列表"产出，三条生成路径共用一份，避免各自漂移。
//
// 设备数超限（StatusDeviceOverLimit）按**软限制**处理（默认）：
// 仍然返回完整可用节点，只在最前面插一条提示节点 ——
// 客户端（MoneyFly）会据此提示"设备数已达上限，请升级设备/删除闲置设备"，但用户照样能连接。
// 这修正了此前的行为：超限直接把节点全换成错误节点，用户看到"请升级设备"且完全连不上，
// 而这类超限往往只是换了台设备/重装客户端，直接断服务并不合理。
func (s *ConfigUpdateService) buildSubscriptionNodes(ctx *SubscriptionContext) []*ProxyNode {
	if ctx.Status == StatusNormal {
		return s.addInfoNodes(ctx.Proxies, ctx)
	}
	// 只有**自研客户端**超限时才软限制（仍可连接 + 提示）；
	// 第三方客户端保持硬限制：只给错误节点（用户明确要求：上限 5 时第 6 台仍返回错误信息）。
	soft := s.isDeviceLimitSoft() && ctx.IsMoneyFlyClient
	if ctx.Status == StatusDeviceOverLimit && soft {
		notice := s.createMessageNode(fmt.Sprintf("⚠️ 设备数已达上限 (%d/%d)｜请升级设备或删除闲置设备", ctx.CurrentDevices, ctx.DeviceLimit))
		return append([]*ProxyNode{notice}, s.addInfoNodes(ctx.Proxies, ctx)...)
	}
	return s.generateErrorNodes(ctx.Status, ctx)
}

// isMoneyFlyRequest 判断本次订阅请求是否来自自研客户端 MoneyFly。
//  1. 优先看它上报的稳定设备 ID（X-MF-Device-Id）—— 自研客户端独有的请求头；
//  2. 兜底看 UA 里的 MoneyFly 标识（老版本客户端可能还没带该头）。
func isMoneyFlyRequest(userAgent string, headers map[string]string) bool {
	if headers != nil && strings.TrimSpace(headers["X-MF-Device-Id"]) != "" {
		return true
	}
	lower := strings.ToLower(userAgent)
	// MBox 是 MoneyFly 的后续版本（同一条自研客户端线，sing-box 内核），
	// 品牌改名后 UA 前缀变成 MBox/，这里必须一并认，否则「设备数超限」的
	// 软限制对 MBox 用户失效（会变成硬失败）。
	return strings.Contains(lower, "moneyfly") || strings.Contains(lower, "mbox")
}

// isDeviceLimitSoft 设备数超限是否走软限制（未加载配置时默认**硬限制**，与线上默认一致）
func (s *ConfigUpdateService) isDeviceLimitSoft() bool {
	s.configMutex.RLock()
	defer s.configMutex.RUnlock()
	if !s.deviceLimitModeLoaded {
		return false
	}
	return s.deviceLimitSoft
}

func (s *ConfigUpdateService) addInfoNodes(proxies []*ProxyNode, ctx *SubscriptionContext) []*ProxyNode {
	exp := "无限期"
	if !ctx.Subscription.ExpireTime.IsZero() {
		exp = utils.FormatBeijingDate(ctx.Subscription.ExpireTime)
	}

	// 增加并发安全读取配置
	s.configMutex.RLock()
	site := s.siteURL
	qq := s.supportQQ
	s.configMutex.RUnlock()

	info := []*ProxyNode{
		s.createMessageNode("📢 官网: " + site),
		s.createMessageNode("⏰ 到期: " + exp),
		s.createMessageNode(fmt.Sprintf("📱 设备: %d/%d", ctx.CurrentDevices, ctx.DeviceLimit)),
	}
	if qq != "" {
		info = append(info, s.createMessageNode("💬 客服: "+qq))
	}
	return append(info, proxies...)
}

func (s *ConfigUpdateService) generateErrorNodes(status SubscriptionStatus, ctx *SubscriptionContext) []*ProxyNode {
	reason, solution := "账户异常", "检测到账户异常，请联系管理员"
	switch status {
	case StatusExpired:
		reason, solution = "订阅已过期", "请前往官网续费 (过期时间: "+utils.FormatBeijingDate(ctx.Subscription.ExpireTime)+")"
	case StatusInactive:
		reason, solution = "订阅已失效", "请联系管理员检查订阅状态"
	case StatusAccountAbnormal:
		reason, solution = "账户异常", "您的账户状态异常或已被禁用，请联系客服"
	case StatusDeviceOverLimit:
		reason = "设备数量超限"
		if ctx.DeviceLimit == 0 {
			// 上限 0 = 该订阅不开放设备使用（管理员的显式选择），
			// 这时让用户"删除不使用的设备"没有意义，直接引导联系客服。
			solution = "该订阅未开放设备使用（设备数上限为 0），请联系客服"
		} else {
			solution = fmt.Sprintf("当前设备 %d/%d，请在官网删除不使用的设备", ctx.CurrentDevices, ctx.DeviceLimit)
		}
	case StatusOldAddress:
		reason, solution = "订阅地址已变更", "请登录官网获取最新的订阅地址"
	case StatusNotFound:
		reason, solution = "订阅不存在", "请检查订阅链接是否正确，或重新复制"
	case StatusSystemError:
		reason, solution = "系统异常", "节点加载失败，请稍后重试或联系管理员"
	}

	// 增加并发安全读取配置
	s.configMutex.RLock()
	site := s.siteURL
	qq := s.supportQQ
	s.configMutex.RUnlock()

	qqMsg := "💬 客服: 请在系统设置中配置"
	if qq != "" {
		qqMsg = "💬 客服: " + qq
	}
	return []*ProxyNode{
		s.createMessageNode("📢 官网: " + site),
		s.createMessageNode("❌ 原因: "+reason, "error"),
		s.createMessageNode("💡 解决: "+solution, "error"),
		s.createMessageNode(qqMsg, "error"),
	}
}

func (s *ConfigUpdateService) createMessageNode(name string, pwd ...string) *ProxyNode {
	p := "info"
	if len(pwd) > 0 {
		p = pwd[0]
	}
	return &ProxyNode{Name: name, Type: "ss", Server: "baidu.com", Port: 1234, Cipher: "aes-128-gcm", Password: p}
}

// 泛型提取字典中的值
func optVal[T any](opts map[string]interface{}, key string) T {
	var zero T
	if opts == nil {
		return zero
	}
	if v, ok := opts[key].(T); ok {
		return v
	}
	return zero
}

func stringSliceFromAny(value interface{}) []string {
	switch v := value.(type) {
	case []string:
		return v
	case []interface{}:
		values := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && s != "" {
				values = append(values, s)
			}
		}
		return values
	case string:
		if v == "" {
			return nil
		}
		parts := strings.Split(v, ",")
		values := make([]string, 0, len(parts))
		for _, part := range parts {
			if part = strings.TrimSpace(part); part != "" {
				values = append(values, part)
			}
		}
		return values
	default:
		return nil
	}
}

func nestedString(opts map[string]interface{}, key, subkey string) string {
	if opts == nil {
		return ""
	}
	if nested, ok := opts[key].(map[string]interface{}); ok {
		if value, ok := nested[subkey].(string); ok {
			return value
		}
	}
	return ""
}

// realityFromMap 从 nodeToMap 的结果中读取 Reality 参数。
// nodeToMap 会把 ProxyNode.Options["reality-opts"] 原样带出（键名与解析层一致：
// public-key / short-id），各客户端生成器都要读它，故统一在此。
func realityFromMap(m map[string]interface{}) (publicKey, shortID string) {
	if ro, ok := m["reality-opts"].(map[string]interface{}); ok {
		publicKey, _ = ro["public-key"].(string)
		shortID, _ = ro["short-id"].(string)
	}
	return strings.TrimSpace(publicKey), strings.TrimSpace(shortID)
}

func wsPathAndHost(opts map[string]interface{}) (path, host string) {
	path = nestedString(opts, "ws-opts", "path")
	if wsOpts, ok := opts["ws-opts"].(map[string]interface{}); ok {
		if headers, ok := wsOpts["headers"].(map[string]interface{}); ok {
			host, _ = headers["Host"].(string)
		}
	}
	return path, host
}

// stripCFEarlyDataParam 去掉 ws path 里的 Cloudflare early-data 参数（ed=…）。
//
// 为什么必须去掉：早先 path 写作 `/?ed=2048`，服务端输出 `path: "/?ed=2048"`
// 本身合法，但客户端会重新序列化 YAML 并丢掉引号，得到 `path: /?ed=2048`——
// 在 flow mapping 中 `?` 是 key indicator，mihomo 报
// `did not find expected ',' or '}'` 并整份配置解析失败（2026-11-02 线上事故）。
// `ed` 仅是早期数据优化参数，去掉后 path 变回 `/`，节点仍可正常握手。
//
// 返回 (新 path, 是否发生改动)。只删 ed，其余 query 原样保留，
// 以免破坏靠 query 自定义路由的节点。
func stripCFEarlyDataParam(path string) (string, bool) {
	if !strings.Contains(path, "?") {
		return "", false
	}
	u, err := url.Parse(path)
	if err != nil || u.RawQuery == "" {
		return "", false
	}
	q := u.Query()
	if _, ok := q["ed"]; !ok {
		return "", false
	}
	q.Del("ed")
	u.RawQuery = q.Encode()
	if u.RawQuery == "" {
		if u.Path == "" {
			return "/", true
		}
		return u.Path, true
	}
	return u.Path + "?" + u.RawQuery, true
}

func sniFromMap(opts map[string]interface{}, fallback string) string {
	sni := optVal[string](opts, "sni")
	if sni == "" {
		sni = optVal[string](opts, "servername")
	}
	if sni == "" {
		sni = fallback
	}
	return sni
}

func (s *ConfigUpdateService) nodeToYAML(node *ProxyNode, indent int) string {
	ind := strings.Repeat(" ", indent)
	m := s.nodeToMap(node)

	// Keep proxy fields in the conventional Clash order. Some clients
	// are lax, but this also makes generated output line up with common
	// converter output and avoids fragile user-side parsing/display code.
	ordered := make([]string, 0, len(m))
	for _, k := range []string{
		"name", "server", "port", "type",
		"uuid", "password", "cipher", "alterId",
		"tls", "tfo", "skip-cert-verify", "servername", "sni", "client-fingerprint",
		"flow", "reality-opts", "network", "ws-opts", "grpc-opts", "h2-opts", "http-opts",
		"alpn", "udp",
	} {
		if _, ok := m[k]; ok {
			ordered = append(ordered, k)
		}
	}
	used := make(map[string]bool, len(ordered))
	for _, k := range ordered {
		used[k] = true
	}
	var rest []string
	for k := range m {
		if !used[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	ordered = append(ordered, rest...)

	// 构建 flow-style YAML
	var parts []string
	for _, k := range ordered {
		parts = append(parts, fmt.Sprintf("%s: %s", s.escapeYAMLKey(k), s.formatYAMLFlow(m[k])))
	}
	return fmt.Sprintf("%s- {%s}\n", ind, strings.Join(parts, ", "))
}

// clashExcludedOptions 定义各协议不应出现在 Clash YAML 输出的 Options 字段。
// 这些字段在 share-link 格式中合法，但在 Clash Meta 的代理配置 schema 中要么不存在，
// 要么属于其他协议（如 encryption 是 Shadowsocks 专用字段，header-type 是 VMess 专用字段）。
var clashExcludedOptions = map[string]map[string]bool{
	"vless":     {"encryption": true, "header-type": true},
	"trojan":    {"encryption": true, "header-type": true},
	"tuic":      {"encryption": true, "header-type": true},
	"hysteria":  {"encryption": true, "header-type": true},
	"hysteria2": {"encryption": true, "header-type": true},
	"anytls":    {"encryption": true, "header-type": true},
}

// socksAuthFromNode 解析 SOCKS/HTTP 代理的用户名与密码。
//
// 为什么需要专门拆（2026-09-22 线上问题：socks 专线节点在 Clash 里一直「超时」）：
// 面板里 socks 节点的凭据有三种存量形态，而 Clash 需要 username / password 两个独立字段，
// 旧实现是把 UUID 整串当作 username、password 留空 —— 认证必然失败，Clash 表现为连接超时。
//
//	形态 1（正常链接 socks5://user:pass@host）：UUID=user，Password=pass
//	形态 2（userinfo 整体 base64：socks://BASE64(user:pass)@host）：UUID=BASE64，Password 空
//	形态 3（GOST：socks://BASE64(user:pass@host:port)?...）：UUID=BASE64（解出来还含 @host）
func socksAuthFromNode(n *ProxyNode) (username, password string) {
	raw := strings.TrimSpace(n.UUID)
	fallbackPwd := strings.TrimSpace(n.Password)
	if raw == "" {
		return "", fallbackPwd
	}

	// 形态 2/3：UUID 是 base64(user:pass) / base64(user:pass@host:port)
	if !strings.Contains(raw, ":") {
		if decoded, err := DecodeBase64(raw); err == nil && strings.Contains(decoded, ":") {
			raw = decoded
		}
	}
	// 形态 3 解出来还带 @host，取 @ 之前的部分
	if at := strings.Index(raw, "@"); at >= 0 {
		raw = raw[:at]
	}

	if parts := strings.SplitN(raw, ":", 2); len(parts) == 2 {
		user, pass := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		if pass == "" {
			pass = fallbackPwd
		}
		return user, pass
	}
	return raw, fallbackPwd
}

func (s *ConfigUpdateService) nodeToMap(n *ProxyNode) map[string]interface{} {
	server, uuid := n.Server, n.UUID
	if n.UUID == "" && (n.Type == "vless" || n.Type == "vmess" || n.Type == "tuic") {
		if decoded, err := base64.StdEncoding.DecodeString(n.Server); err == nil {
			decodedStr := string(decoded)
			if strings.Contains(decodedStr, "@") {
				parts := strings.Split(decodedStr, "@")
				if len(parts) == 2 {
					uuidPart := parts[0]
					if strings.Contains(uuidPart, ":") {
						uuidPart = strings.Split(uuidPart, ":")[1]
					}
					uuid = uuidPart

					serverPart := parts[1]
					if strings.Contains(serverPart, ":") {
						server = strings.Split(serverPart, ":")[0]
					} else {
						server = serverPart
					}
				}
			}
		}
	}

	res := map[string]interface{}{"name": n.Name, "type": n.Type, "server": server, "port": n.Port}

	if n.Type == "ss" || n.Type == "trojan" || n.Type == "ssr" || n.Type == "tuic" || n.Type == "anytls" || strings.HasPrefix(n.Type, "hysteria") || strings.HasPrefix(n.Type, "socks") || n.Type == "http" {
		res["password"] = n.Password
	}

	// consumed tracks keys already processed in the switch below, so they are
	// NOT blindly copied from n.Options in the final copy loop. Using a set
	// avoids mutating the input node's Options map (read-only contract).
	consumed := map[string]bool{}

	switch n.Type {
	case "ss":
		if n.Cipher != "" {
			res["cipher"] = n.Cipher
		}
		if p := optVal[string](n.Options, "plugin"); p != "" {
			res["plugin"] = p
			consumed["plugin"] = true
			if popt := optVal[map[string]interface{}](n.Options, "plugin-opts"); popt != nil {
				res["plugin-opts"] = popt
				consumed["plugin-opts"] = true
			}
		}
	case "vmess":
		if uuid != "" {
			res["uuid"] = uuid
		}
		res["alterId"], res["cipher"] = optVal[int](n.Options, "alterId"), "auto"
		if n.Cipher != "" {
			res["cipher"] = n.Cipher
		}
	case "vless", "tuic":
		if uuid != "" {
			res["uuid"] = uuid
		}
		if n.Type == "tuic" {
			if _, ok := n.Options["disable-sni"]; !ok {
				res["disable-sni"] = false
			}
			if _, ok := n.Options["reduce-rtt"]; !ok {
				res["reduce-rtt"] = false
			}
			res["request-timeout"] = 15000
			res["udp-relay-mode"] = "native"
			if cc := optVal[string](n.Options, "congestion_control"); cc != "" {
				res["congestion-controller"] = cc
				consumed["congestion_control"] = true
			} else if cc := optVal[string](n.Options, "congestion-controller"); cc != "" {
				res["congestion-controller"] = cc
				consumed["congestion-controller"] = true
			}
			if sni := optVal[string](n.Options, "servername"); sni != "" {
				res["sni"] = sni
				consumed["servername"] = true
			}
		}
	case "ssr":
		if n.Cipher != "" {
			res["cipher"] = n.Cipher
		}
	case "anytls":
		res["udp"] = n.UDP
		if sni := optVal[string](n.Options, "servername"); sni != "" {
			res["sni"] = sni
			consumed["servername"] = true
		}
	case "hysteria", "hysteria2":
		if res["password"] == "" {
			res["password"] = optVal[string](n.Options, "auth")
			consumed["auth"] = true
		}
		if n.Type == "hysteria2" {
			res["auth"] = res["password"]
		}
	case "socks", "socks5", "http":
		// 凭据必须拆成 username / password 两个字段（UUID 里可能是明文 user:pass，
		// 也可能是 base64(user:pass) 的存量形态）；旧实现把 UUID 整串当 username、
		// password 留空 → Clash 认证失败，表现为节点「超时」。
		if user, pass := socksAuthFromNode(n); user != "" {
			res["username"] = user
			if pass != "" {
				res["password"] = pass
			}
		}
	}

	if n.TLS || n.Type == "tuic" || n.Type == "anytls" {
		res["tls"] = true
	}
	if (n.Type == "vless" || n.Type == "vmess" || n.Type == "trojan") && n.TLS {
		res["tfo"] = false
	}
	if n.Network != "" && n.Network != "tcp" {
		res["network"] = n.Network
	}
	if n.UDP && n.Type != "vless" && n.Type != "vmess" {
		res["udp"] = true
	}

	excludes := clashExcludedOptions[n.Type]
	for k, v := range n.Options {
		// 跳过已在 switch 中显式处理过的 key，避免覆盖正确的值
		if consumed[k] {
			continue
		}
		// alterId 是 VMess 专用字段，不输出到 Clash YAML
		if k == "alterId" && n.Type == "vmess" {
			continue
		}
		// 协议感知排除：跳过已知对当前协议无效的字段
		if excludes != nil && excludes[k] {
			continue
		}
		res[k] = v
	}

	// servername → sni：仅 trojan/hysteria/hysteria2/naive 使用 sni 字段
	// vless/vmess 使用 servername，不能转换；tuic/anytls 已在 switch 中处理
	if _, hasSNI := res["sni"]; !hasSNI {
		if sn, ok := res["servername"]; ok {
			switch n.Type {
			case "trojan", "hysteria", "hysteria2", "naive":
				res["sni"] = sn
				delete(res, "servername")
			}
		}
	}

	// ws-opts.path 里的 Cloudflare early-data 参数：必须去掉。
	//
	// 事故（2026-11-02）：mux 订阅导入的 210 个 CDN 节点 path 是 `/?ed=2048`。
	// 服务端输出 `path: "/?ed=2048"`（引号合法），但客户端（MoneyFly App）拿到
	// 配置后**重新序列化** YAML 时会丢掉这层引号 → `path: /?ed=2048`。
	// 在 flow mapping 里 `?` 是 key indicator，mihomo（yaml.v3）解析到该行就报
	//   Parse config error: yaml: line 489: did not find expected ',' or '}'
	// 整份配置作废、内核退出 code 1，用户表现为"连接失败"。
	// 实测：`path: /?ed=2048` 非法，`path: /` 与 `path: /%3Fed=2048` 合法。
	//
	// `ed`（early data）只是性能参数，去掉不影响连通性；保留 path 主体与其余
	// 查询参数，避免误伤依赖 query 自定义路由的节点。
	if ws, ok := res["ws-opts"].(map[string]interface{}); ok {
		if p, ok := ws["path"].(string); ok {
			if np, changed := stripCFEarlyDataParam(p); changed {
				// 节点 Options 是共享缓存数据，必须浅拷贝后再改，
				// 否则会把同一节点后续请求的 path 也改掉（污染缓存）。
				cloned := make(map[string]interface{}, len(ws))
				for k, v := range ws {
					cloned[k] = v
				}
				cloned["path"] = np
				res["ws-opts"] = cloned
			}
		}
	}

	// skip-cert-verify：**尊重节点自己的设置**。
	// 旧实现这里调 shouldClashSkipCertVerify()，而那个函数判断的其实是"是否启用 TLS"，
	// 于是所有开了 TLS 的 vless/vmess/trojan/hysteria/hysteria2 节点都被强制
	// skip-cert-verify=true —— 现网 390 个节点被改，其中 358 个节点自己明确要求校验证书，
	// 等于我们替客户关掉了 TLS 证书校验（可被中间人）。
	// 现在只在"运维兜底开关"打开时才恢复旧的强制行为（一键回滚，无需重新构建）。
	if s.forceSkipCertVerifyEnabled() && nodeUsesTLS(n) {
		res["skip-cert-verify"] = true
	}

	return res
}

// forceSkipCertVerifyEnabled 运维兜底：强制所有 TLS 节点跳过证书校验（即旧行为）。
// 用途：万一有节点的证书是自签的、尊重节点设置后连不上，可一键恢复，不必重新发版。
// 优先级：环境变量 MF_FORCE_SKIP_CERT_VERIFY=1 > system_configs(node_output/force_skip_cert_verify)。
// 结果缓存 30s，避免逐节点查库（一次订阅要处理数百个节点）。
func (s *ConfigUpdateService) forceSkipCertVerifyEnabled() bool {
	if v := strings.ToLower(strings.TrimSpace(os.Getenv("MF_FORCE_SKIP_CERT_VERIFY"))); v == "1" || v == "true" || v == "yes" || v == "on" {
		return true
	}
	if t := forceSCVCacheAt.Load(); t > 0 && time.Since(time.Unix(0, t)) < 30*time.Second {
		return forceSCVCacheVal.Load() == 1
	}
	on := int64(0)
	if s.db != nil {
		var cfg models.SystemConfig
		if err := s.db.Where("category = ? AND key = ?", "node_output", "force_skip_cert_verify").First(&cfg).Error; err == nil {
			switch strings.ToLower(strings.TrimSpace(cfg.Value)) {
			case "1", "true", "yes", "on":
				on = 1
			}
		}
	}
	forceSCVCacheVal.Store(on)
	forceSCVCacheAt.Store(time.Now().UnixNano())
	return on == 1
}

var (
	forceSCVCacheVal atomic.Int64
	forceSCVCacheAt  atomic.Int64
)

// nodeUsesTLS 该节点是否走 TLS 连接（原名 shouldClashSkipCertVerify，
// 名字误导：它判断的是"是否用 TLS"，不是"是否该跳过证书校验"，曾被当成后者误用）。
func nodeUsesTLS(n *ProxyNode) bool {
	switch n.Type {
	case "vless", "vmess", "trojan", "hysteria", "hysteria2":
		return n.TLS
	case "tuic", "anytls":
		return true
	default:
		return false
	}
}

var yaml11DateRe = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`) // YAML 1.1 timestamp 纯日期形式

// yaml11NumericLike 判断字符串是否会被 YAML 1.1 解析器（如 js-yaml 3）解析为
// 非字符串标量（数字 / 布尔 / null / 时间戳）。命中必须加引号，否则 Clash 系客户端的
// YAML 预处理会改变类型（典型事故：short-id: 953e8078 → .inf）。
func yaml11NumericLike(str string) bool {
	trimmed := strings.TrimSpace(str)
	if trimmed == "" {
		return false
	}
	switch strings.ToLower(trimmed) {
	case "true", "false", "yes", "no", "on", "off", "null", "~",
		".inf", "+.inf", "-.inf", ".nan", "+.nan", "-.nan":
		return true
	}
	plain := strings.ReplaceAll(trimmed, "_", "")
	if _, err := strconv.ParseInt(plain, 0, 64); err == nil {
		return true
	}
	if _, err := strconv.ParseUint(plain, 0, 64); err == nil {
		return true
	}
	// 关键：ErrRange（数值溢出，如 953e8078 → +Inf）也是数字形式，必须加引号。
	// 只判 err == nil 会漏掉本 bug —— yaml.v3 对它保持字符串，但 js-yaml 3
	// 的浮点正则命中并解析成 Infinity。
	if _, err := strconv.ParseFloat(plain, 64); err == nil || errors.Is(err, strconv.ErrRange) {
		return true
	}
	return yaml11DateRe.MatchString(trimmed)
}

func (s *ConfigUpdateService) escapeYAMLString(str string) string {
	// 非法 UTF-8 必须先净化：YAML 是 UTF-8 文档，任何非法字节都会让**整份配置解析失败**
	// （客户端内核原话：`Parse config error: yaml: line N: did not find expected ',' or '}'`
	//  或 `yaml: invalid leading UTF-8 octet`）。
	// 现网真实来源：某 ssr 节点的 remarks 经 base64 解码后含非法字节（\xfd），
	// 入库后渲染期被 yaml 解析器拒绝（server.log 实测 104 次 nodeToYAMLFlowNode failed）。
	// 这里是**所有标量输出的唯一漏斗**（节点名/自定义节点/信息节点/订阅名都走它），
	// 因此在这一层净化即可保证产物永远是合法 UTF-8——不论数据从哪条路径进来。
	str = strings.ToValidUTF8(str, "\uFFFD")
	if str == "" {
		return `""`
	}
	needQuote := strings.ContainsAny(str, ":\"'\n\r	 #@&*?|>!%`[]{},\x00") ||
		strings.HasPrefix(str, " ") || strings.HasSuffix(str, " ") ||
		strings.HasPrefix(str, "-") || strings.HasPrefix(str, "0x")

	if yaml11NumericLike(str) {
		needQuote = true
	}

	if needQuote {
		escaped := strings.ReplaceAll(str, "\\", "\\\\")
		escaped = strings.ReplaceAll(escaped, "\"", "\\\"")
		escaped = strings.ReplaceAll(escaped, "\n", "\\n")
		escaped = strings.ReplaceAll(escaped, "\r", "\\r")
		return fmt.Sprintf(`"%s"`, escaped)
	}
	return str
}

// escapeYAMLKey 对 flow-style YAML 的 key 做引号处理
func (s *ConfigUpdateService) escapeYAMLKey(key string) string {
	key = strings.ToValidUTF8(key, "\uFFFD") // 同上：非法 UTF-8 会让整份 YAML 解析失败
	if strings.ContainsAny(key, ":{}\"'[]#,>&*?|!%@`\t\x00") ||
		strings.HasPrefix(key, " ") || strings.HasSuffix(key, " ") {
		return fmt.Sprintf(`"%s"`, strings.ReplaceAll(key, "\"", "\\\""))
	}
	return key
}

// formatYAMLFlow 将值序列化为 flow-style YAML 行内格式
func (s *ConfigUpdateService) formatYAMLFlow(v interface{}) string {
	if v == nil {
		return "null"
	}
	switch val := v.(type) {
	case bool:
		if val {
			return "true"
		}
		return "false"
	case int:
		return fmt.Sprintf("%d", val)
	case int64:
		return fmt.Sprintf("%d", val)
	case float64:
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%f", val), "0"), ".")
	case string:
		return s.escapeYAMLString(val)
	case map[string]interface{}:
		if len(val) == 0 {
			return "{}"
		}
		var keys []string
		for k := range val {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var pairs []string
		for _, k := range keys {
			pairs = append(pairs, fmt.Sprintf("%s: %s", s.escapeYAMLKey(k), s.formatYAMLFlow(val[k])))
		}
		return fmt.Sprintf("{%s}", strings.Join(pairs, ", "))
	case []interface{}:
		if len(val) == 0 {
			return "[]"
		}
		var items []string
		for _, item := range val {
			items = append(items, s.formatYAMLFlow(item))
		}
		return fmt.Sprintf("[%s]", strings.Join(items, ", "))
	case []string:
		if len(val) == 0 {
			return "[]"
		}
		var items []string
		for _, item := range val {
			items = append(items, s.escapeYAMLString(item))
		}
		return fmt.Sprintf("[%s]", strings.Join(items, ", "))
	default:
		return s.escapeYAMLString(fmt.Sprintf("%v", val))
	}
}

func (s *ConfigUpdateService) NodeToLink(node *ProxyNode) string { return s.nodeToLink(node) }

func (s *ConfigUpdateService) nodeToLink(n *ProxyNode) string {
	switch n.Type {
	case "vmess":
		return s.vmessToLink(n)
	case "ss":
		return s.shadowsocksToLink(n)
	case "ssr":
		return s.nodeToSSRLink(n)
	case "vless", "trojan", "hysteria", "hysteria2", "tuic", "anytls":
		scheme, user, pwd := n.Type, n.UUID, n.Password
		if n.Type == "trojan" || n.Type == "hysteria2" || n.Type == "anytls" {
			user, pwd = pwd, ""
		} else if n.Type == "hysteria" {
			user = ""
		}
		return s.buildStandardNodeURL(scheme, user, pwd, n.Server, n.Port, n.Name, s.getQueryFromOptions(n))
	// naive / naive+https 已刻意不在此处：该协议不在任何输出格式的渲染白名单内，
	// 保留分支只会让链路层生成一个连自己都解析不回来的链接。
	case "socks", "socks5":
		sc := "socks5"
		if n.Type == "socks" {
			sc = "socks"
		}
		// GOST format: socks://base64(user:pass@host:port)?remarks=...&gost=base64(json)
		if n.Network == "ws" {
			return s.socksGOSTToLink(n, sc)
		}
		return s.buildStandardNodeURL(sc, n.UUID, n.Password, n.Server, n.Port, n.Name, nil)
	case "http":
		sc := "http"
		if n.TLS {
			sc = "https"
		}
		return s.buildStandardNodeURL(sc, n.UUID, n.Password, n.Server, n.Port, n.Name, s.getQueryFromOptions(n))
	}
	return ""
}

func (s *ConfigUpdateService) buildStandardNodeURL(sch, usr, pwd, hst string, prt int, frag string, q url.Values) string {
	u := &url.URL{Scheme: sch, Host: fmt.Sprintf("%s:%d", hst, prt), Fragment: frag}
	if usr != "" {
		if pwd != "" {
			u.User = url.UserPassword(usr, pwd)
		} else {
			u.User = url.User(usr)
		}
	} else if pwd != "" {
		u.User = url.User(pwd)
	}
	if q != nil && len(q) > 0 {
		u.RawQuery = q.Encode()
	}
	return u.String()
}

func (s *ConfigUpdateService) socksGOSTToLink(n *ProxyNode, scheme string) string {
	// Rebuild: socks://base64(user%3Apass@host:port)?remarks=name&gost=base64(json)
	auth := url.QueryEscape(n.UUID) + ":" + n.Password + "@" + n.Server + ":" + fmt.Sprintf("%d", n.Port)
	encoded := base64.StdEncoding.EncodeToString([]byte(auth))

	q := url.Values{}
	q.Set("remarks", n.Name)

	// Rebuild gost JSON from ws-opts
	gostCfg := map[string]string{"route": "ws"}
	if wsOpts := optVal[map[string]interface{}](n.Options, "ws-opts"); wsOpts != nil {
		if p := optVal[string](wsOpts, "path"); p != "" {
			gostCfg["path"] = p
		}
		if hdrs := optVal[map[string]interface{}](wsOpts, "headers"); hdrs != nil {
			if h := optVal[string](hdrs, "Host"); h != "" {
				gostCfg["host"] = h
			}
		}
	}
	if gj, err := json.Marshal(gostCfg); err == nil {
		q.Set("gost", base64.StdEncoding.EncodeToString(gj))
	}

	return scheme + "://" + encoded + "?" + q.Encode()
}

func (s *ConfigUpdateService) getQueryFromOptions(n *ProxyNode) url.Values {
	q := url.Values{}
	if n.Options == nil {
		return q
	}

	if sni := optVal[string](n.Options, "servername"); sni != "" {
		q.Set("sni", sni)
	}
	if peer := optVal[string](n.Options, "peer"); peer != "" && (q.Get("sni") == "" || n.Type == "anytls") {
		q.Set("peer", peer)
	}
	if optVal[bool](n.Options, "skip-cert-verify") {
		q.Set("insecure", "1")
		q.Set("allow_insecure", "1")
	}
	if fp := optVal[string](n.Options, "client-fingerprint"); fp != "" {
		q.Set("fp", fp)
	}
	if alpn := n.Options["alpn"]; alpn != nil {
		if strs, ok := alpn.([]string); ok && len(strs) > 0 {
			q.Set("alpn", strings.Join(strs, ","))
		} else if infs, ok := alpn.([]interface{}); ok {
			var tmp []string
			for _, v := range infs {
				if str, ok := v.(string); ok {
					tmp = append(tmp, str)
				}
			}
			if len(tmp) > 0 {
				q.Set("alpn", strings.Join(tmp, ","))
			}
		}
	}

	switch n.Type {
	case "vless", "trojan":
		if n.Network != "" {
			q.Set("type", n.Network)
		}
		if ws := optVal[map[string]interface{}](n.Options, "ws-opts"); ws != nil {
			if path := optVal[string](ws, "path"); path != "" {
				q.Set("path", path)
			}
			if hdrs := optVal[map[string]interface{}](ws, "headers"); hdrs != nil {
				if h := optVal[string](hdrs, "Host"); h != "" {
					q.Set("host", h)
				}
			} else if hm, ok := ws["headers"].(map[string]string); ok && hm["Host"] != "" {
				q.Set("host", hm["Host"])
			}
			// HTTPUpgrade：DB 里存成 ws-opts.v2ray-http-upgrade（Clash 风格），
			// 但 vless/trojan 分享链接必须发 type=httpupgrade，否则客户端按普通 ws
			// 连接，服务端按 httpupgrade 监听 → 握手失败，节点看起来"超时"。
			if up, ok := ws["v2ray-http-upgrade"].(bool); ok && up {
				q.Set("type", "httpupgrade")
			}
		}
		if grpc := optVal[map[string]interface{}](n.Options, "grpc-opts"); grpc != nil {
			if sn := optVal[string](grpc, "grpc-service-name"); sn != "" {
				q.Set("serviceName", sn)
			}
		}
		if h2 := optVal[map[string]interface{}](n.Options, "h2-opts"); h2 != nil {
			if p := optVal[string](h2, "path"); p != "" {
				q.Set("path", p)
			}
			if hs, ok := h2["host"].([]string); ok && len(hs) > 0 {
				q.Set("host", hs[0])
			}
		}
		if ht := optVal[string](n.Options, "header-type"); ht != "" {
			q.Set("headerType", ht)
		}
		if n.Type == "vless" {
			if n.TLS {
				if real := optVal[map[string]interface{}](n.Options, "reality-opts"); real != nil {
					q.Set("security", "reality")
					if pbk := optVal[string](real, "public-key"); pbk != "" {
						q.Set("pbk", pbk)
					}
					if sid := optVal[string](real, "short-id"); sid != "" {
						q.Set("sid", sid)
					}
					if pqv := optVal[string](real, "pqv"); pqv != "" {
						q.Set("pqv", pqv)
					}
				} else {
					q.Set("security", "tls")
				}
			}
			if f := optVal[string](n.Options, "flow"); f != "" {
				q.Set("flow", f)
			}
			if e := optVal[string](n.Options, "encryption"); e != "" {
				q.Set("encryption", e)
			}
		}
	case "hysteria", "hysteria2":
		if a := optVal[string](n.Options, "auth"); a != "" {
			q.Set("auth", a)
		}
		if up := optVal[string](n.Options, "up"); up != "" {
			t := strings.TrimSuffix(up, " mbps")
			q.Set("upmbps", t)
			q.Set("mbpsUp", t)
		}
		if dn := optVal[string](n.Options, "down"); dn != "" {
			t := strings.TrimSuffix(dn, " mbps")
			q.Set("downmbps", t)
			q.Set("mbpsDown", t)
		}
		// Hysteria2 的 salamander 混淆参数：采集解析时已保存到 Options，
		// 生成链接时必须一并回填，否则客户端拿到的是“缺少 obfs”的无效链接（连接超时）。
		if obfs := optVal[string](n.Options, "obfs"); obfs != "" {
			q.Set("obfs", obfs)
		}
		if obfsPwd := optVal[string](n.Options, "obfs-password"); obfsPwd != "" {
			q.Set("obfs-password", obfsPwd)
		}
	case "tuic":
		if cc := optVal[string](n.Options, "congestion_control"); cc != "" {
			q.Set("congestion_control", cc)
		}
		if mode := optVal[string](n.Options, "udp_relay_mode"); mode != "" {
			q.Set("udp_relay_mode", mode)
		}
	case "naive":
		if optVal[bool](n.Options, "padding") {
			q.Set("padding", "true")
		}
	}
	return q
}

func (s *ConfigUpdateService) vmessToLink(p *ProxyNode) string {
	net, obfs := p.Network, "none"
	if net == "http" {
		net, obfs = "tcp", "http"
	}
	d := map[string]interface{}{
		"v": "2", "ps": p.Name, "add": p.Server, "port": p.Port, "id": p.UUID, "net": net, "type": obfs,
		"tls": "", "sni": "", "host": "", "path": "", "aid": 0, "scy": "auto",
	}
	if p.TLS {
		d["tls"] = "tls"
	}
	if p.Options != nil {
		if aid, ok := p.Options["alterId"]; ok {
			d["aid"] = aid
		}
		if c := optVal[string](p.Options, "cipher"); c != "" {
			d["scy"] = c
		}
		if sni := optVal[string](p.Options, "servername"); sni != "" {
			d["sni"] = sni
		}
		if optVal[bool](p.Options, "skip-cert-verify") {
			d["insecure"] = "1"
		}
		if ws := optVal[map[string]interface{}](p.Options, "ws-opts"); ws != nil {
			if path := optVal[string](ws, "path"); path != "" {
				d["path"] = path
			}
			if hdrs := optVal[map[string]interface{}](ws, "headers"); hdrs != nil {
				if h := optVal[string](hdrs, "Host"); h != "" {
					d["host"] = h
				}
			}
			// HTTPUpgrade 的 vmess 链接必须写 net=httpupgrade（不是 ws），
			// 否则订阅里的 VMess-HTTPUpgrade 节点在 v2rayN/小火箭等客户端上连不上。
			if up, ok := ws["v2ray-http-upgrade"].(bool); ok && up {
				d["net"] = "httpupgrade"
			}
		}
		if http := optVal[map[string]interface{}](p.Options, "http-opts"); http != nil {
			if ps, ok := http["path"].([]string); ok && len(ps) > 0 {
				d["path"] = ps[0]
			}
			if hdrs := optVal[map[string]interface{}](http, "headers"); hdrs != nil {
				if hs, ok := hdrs["Host"].([]string); ok && len(hs) > 0 {
					d["host"] = hs[0]
				}
			}
		}
		if h2 := optVal[map[string]interface{}](p.Options, "h2-opts"); h2 != nil {
			if path := optVal[string](h2, "path"); path != "" {
				d["path"] = path
			}
			if hs, ok := h2["host"].([]string); ok && len(hs) > 0 {
				d["host"] = hs[0]
			}
		}
		if grpc := optVal[map[string]interface{}](p.Options, "grpc-opts"); grpc != nil {
			if sn := optVal[string](grpc, "grpc-service-name"); sn != "" {
				d["path"] = sn
			}
		}
	}
	jd, _ := json.Marshal(d)
	return "vmess://" + base64.StdEncoding.EncodeToString(jd)
}

func (s *ConfigUpdateService) shadowsocksToLink(p *ProxyNode) string {
	enc := base64.StdEncoding.EncodeToString([]byte(p.Cipher + ":" + p.Password))
	var q url.Values
	if pn := optVal[string](p.Options, "plugin"); pn != "" {
		q, ps := url.Values{}, pn
		if pn == "obfs" {
			ps = "obfs-local"
		}
		if po := optVal[map[string]interface{}](p.Options, "plugin-opts"); po != nil {
			if m := optVal[string](po, "mode"); m != "" {
				ps += ";obfs=" + m
			}
			if h := optVal[string](po, "host"); h != "" {
				ps += ";obfs-host=" + h
			}
			if path := optVal[string](po, "path"); path != "" {
				ps += ";obfs-uri=" + path
			}
			if optVal[bool](po, "tls") {
				ps += ";tls"
			}
		}
		q.Set("plugin", ps)
	}
	return s.buildStandardNodeURL("ss", enc, "", p.Server, p.Port, p.Name, q)
}

func (s *ConfigUpdateService) nodeToSSRLink(n *ProxyNode) string {
	gs := func(k, d string) string {
		if v := optVal[string](n.Options, k); v != "" {
			return v
		}
		return d
	}
	str := fmt.Sprintf("%s:%d:%s:%s:%s:%s/?obfsparam=%s&protoparam=%s&remarks=%s&group=%s",
		n.Server, n.Port, gs("protocol", "origin"), n.Cipher, gs("obfs", "plain"),
		base64.RawURLEncoding.EncodeToString([]byte(n.Password)),
		base64.RawURLEncoding.EncodeToString([]byte(gs("obfs-param", ""))),
		base64.RawURLEncoding.EncodeToString([]byte(gs("protocol-param", ""))),
		base64.RawURLEncoding.EncodeToString([]byte(n.Name)),
		base64.RawURLEncoding.EncodeToString([]byte("GoWeb")))
	return "ssr://" + base64.RawURLEncoding.EncodeToString([]byte(str))
}

// ===========================================================================
// 多客户端订阅生成器 (Multi-Client Subscription Generators)
// ===========================================================================

// GenerateClientConfig 根据客户端类型生成对应的订阅配置
// subType: clash, clashmeta, stash, surge, quantumultx, loon, singbox, shadowrocket, universal
func (s *ConfigUpdateService) GenerateClientConfig(token, clientIP, userAgent, subType string, mfHeaders ...map[string]string) (responseData, contentType, fileName string) {
	return s.generateClientConfig(token, clientIP, userAgent, subType, nil, mfHeaders...)
}

func (s *ConfigUpdateService) GenerateClientConfigWithExcludedProtocols(token, clientIP, userAgent, subType string, excludedProtocols []string, mfHeaders ...map[string]string) (responseData, contentType, fileName string) {
	excluded := make(map[string]bool, len(excludedProtocols))
	for _, protocol := range excludedProtocols {
		protocol = strings.ToLower(strings.TrimSpace(protocol))
		if protocol != "" {
			excluded[protocol] = true
		}
	}
	return s.generateClientConfig(token, clientIP, userAgent, subType, excluded, mfHeaders...)
}

func (s *ConfigUpdateService) generateClientConfig(token, clientIP, userAgent, subType string, excludedProtocols map[string]bool, mfHeaders ...map[string]string) (responseData, contentType, fileName string) {
	s.refreshSystemConfigIfStale()

	ctx := s.GetSubscriptionContext(token, clientIP, userAgent, mfHeaders...)
	var nodes []*ProxyNode
	nodes = s.buildSubscriptionNodes(ctx)

	subName := s.GenerateSubscriptionName(ctx)
	siteURL := s.siteURL

	// 每个输出格式都统一走 buildVerifiedPayload：
	//   凭据规范化（全部格式受益）→ 按格式能力剔除 → 渲染 → **结构/语法整体校验**
	//   → 失败则折半定位只丢该节点 → 复检 → 按(格式+指纹)缓存 / 回退上一份已验证产物。
	// 目标是"任何格式都不会因为一个坏节点而整份失效"，且不依赖任何客户端内核。
	switch subType {
	case "clash", "clashmeta", "stash":
		nodes = s.applySubscriptionFilters(nodes, "clash_protocols", userAgent, excludedProtocols)
		// Clash：先内核自检（静态+内核两层），再套一层纯结构校验（悬空引用/空分组/字段缺失）
		renderClash := func(ns []*ProxyNode) string {
			if ctx.Status == StatusNormal {
				return s.buildSelfCheckedClashConfig(ns, ctx, token)
			}
			return s.generateClashYAML(ns, ctx)
		}
		rc := s.buildVerifiedPayload(FmtClash, nodes, renderClash, token)
		return rc.Payload, "text/yaml; charset=utf-8", subName + ".yaml"

	case "surge":
		nodes = s.applySubscriptionFilters(nodes, "clash_protocols", userAgent, excludedProtocols)
		r := s.buildVerifiedPayload(FmtSurge, nodes, func(ns []*ProxyNode) string {
			return s.generateSurgeConfig(ns, siteURL)
		}, token)
		return r.Payload, "text/plain; charset=utf-8", subName + ".conf"

	case "singbox", "sing-box":
		nodes = s.applySubscriptionFilters(nodes, "clash_protocols", userAgent, excludedProtocols)
		r := s.buildVerifiedPayload(FmtSingBox, nodes, func(ns []*ProxyNode) string {
			return s.generateSingBoxConfig(ns)
		}, token)
		return r.Payload, "application/json; charset=utf-8", subName + ".json"

	case "quantumult", "quantumultx":
		nodes = s.applySubscriptionFilters(nodes, "clash_protocols", userAgent, excludedProtocols)
		r := s.buildVerifiedPayload(FmtQuantumultX, nodes, func(ns []*ProxyNode) string {
			return s.generateQuantumultXConfig(ns, siteURL)
		}, token)
		return r.Payload, "text/plain; charset=utf-8", subName + ".conf"

	case "loon":
		nodes = s.applySubscriptionFilters(nodes, "clash_protocols", userAgent, excludedProtocols)
		r := s.buildVerifiedPayload(FmtLoon, nodes, func(ns []*ProxyNode) string {
			return s.generateLoonConfig(ns, siteURL)
		}, token)
		return r.Payload, "text/plain; charset=utf-8", subName + ".conf"

	default:
		// universal / shadowrocket / v2ray — 所有类型的 base64 链接
		// 注意：这里**不再**按 v2rayN UA 过滤 socks —— v2rayN 支持 socks/socks5
		// （Xray/v2ray-core 的 socks outbound 是标准协议，也支持 socks:// 分享链接）。
		// 旧实现会依据 UA 里的 "v2rayn" 丢掉 socks 节点，属错误假设，已移除。
		nodes = s.applySubscriptionFilters(nodes, "universal_protocols", userAgent, excludedProtocols)
		r := s.buildVerifiedPayload(FmtLinksBase64, nodes, func(ns []*ProxyNode) string {
			return s.renderLinksPayload(ns, false)
		}, token)
		return r.Payload, "text/plain; charset=utf-8", subName
	}
}

// generateSurgeConfig 生成 Surge 订阅配置
func (s *ConfigUpdateService) generateSurgeConfig(proxies []*ProxyNode, siteURL string) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("# %s Surge Config\n", siteURL))
	sb.WriteString("[Proxy]\n")
	sb.WriteString("DIRECT = direct\n")

	var names []string
	for _, n := range proxies {
		if n.Server == "baidu.com" {
			continue
		}
		line := s.proxyNodeToSurgeLine(n)
		if line != "" {
			sb.WriteString(line + "\n")
			names = append(names, s.safeSurgeName(n.Name))
		}
	}

	sb.WriteString("\n[Proxy Group]\n")
	if len(names) > 0 {
		joined := strings.Join(names, ", ")
		sb.WriteString(fmt.Sprintf("Proxy = select, AutoTest, DIRECT, %s\n", joined))
		sb.WriteString(fmt.Sprintf("AutoTest = url-test, %s, url=http://www.gstatic.com/generate_204, interval=300, tolerance=50\n", joined))
	} else {
		sb.WriteString("Proxy = select, DIRECT\n")
	}

	sb.WriteString("\n[Rule]\n")
	sb.WriteString("DOMAIN-SET,https://cdn.jsdelivr.net/gh/Loyalsoldier/surge-rules@release/reject.txt,REJECT\n")
	sb.WriteString("DOMAIN-SET,https://cdn.jsdelivr.net/gh/Loyalsoldier/surge-rules@release/proxy.txt,Proxy\n")
	sb.WriteString("DOMAIN-SET,https://cdn.jsdelivr.net/gh/Loyalsoldier/surge-rules@release/direct.txt,DIRECT\n")
	sb.WriteString("RULE-SET,https://cdn.jsdelivr.net/gh/Loyalsoldier/surge-rules@release/cncidr.txt,DIRECT\n")
	sb.WriteString("GEOIP,CN,DIRECT,no-resolve\n")
	sb.WriteString("FINAL,Proxy,dns-failed\n")
	return sb.String()
}

// proxyNodeToSurgeLine 将 ProxyNode 转为 Surge 格式的一行
func (s *ConfigUpdateService) proxyNodeToSurgeLine(n *ProxyNode) string {
	m := s.nodeToMap(n)
	name := s.safeSurgeName(n.Name)
	host := fmt.Sprintf("%v", m["server"])
	port := fmt.Sprintf("%d", n.Port)

	switch n.Type {
	case "ss":
		cipher := optVal[string](m, "cipher")
		password := optVal[string](m, "password")
		if cipher == "" || host == "" {
			return ""
		}
		return fmt.Sprintf("%s = ss, %s, %s, encrypt-method=%s, password=%s", name, host, port, cipher, password)

	case "trojan":
		password := optVal[string](m, "password")
		sni := sniFromMap(m, host)
		parts := []string{fmt.Sprintf("%s = trojan, %s, %s, password=%s, sni=%s", name, host, port, password, sni)}
		if optVal[bool](m, "skip-cert-verify") {
			parts = append(parts, "skip-cert-verify=true")
		}
		if network := optVal[string](m, "network"); network == "ws" {
			path, host := wsPathAndHost(m)
			parts = append(parts, fmt.Sprintf("ws=true, ws-path=%s", path))
			if host != "" {
				parts = append(parts, fmt.Sprintf("ws-headers=Host:%s", host))
			}
		}
		return strings.Join(parts, ", ")

	case "vmess":
		uuid := optVal[string](m, "uuid")
		parts := []string{fmt.Sprintf("%s = vmess, %s, %s, username=%s, tls=%t, vmess-aead=true", name, host, port, uuid, optVal[bool](m, "tls"))}
		if network := optVal[string](m, "network"); network == "ws" {
			path, wsHost := wsPathAndHost(m)
			sni := wsHost
			if sni == "" {
				sni = host
			}
			parts = append(parts, fmt.Sprintf("ws=true, ws-path=%s, sni=%s", path, sni))
			if wsHost != "" {
				parts = append(parts, fmt.Sprintf("ws-headers=Host:%s", wsHost))
			}
		}
		if optVal[bool](m, "skip-cert-verify") {
			parts = append(parts, "skip-cert-verify=true")
		}
		return strings.Join(parts, ", ")

	case "vless":
		// Surge does not document VLESS as a supported proxy policy type.
		return ""

	case "socks", "socks5":
		user := optVal[string](m, "username")
		pass := optVal[string](m, "password")
		if user == "" {
			return fmt.Sprintf("%s = socks5, %s, %s", name, host, port)
		}
		return fmt.Sprintf("%s = socks5, %s, %s, username=%s, password=%s", name, host, port, user, pass)

	case "http":
		user := optVal[string](m, "username")
		pass := optVal[string](m, "password")
		if user == "" {
			return fmt.Sprintf("%s = http, %s, %s", name, host, port)
		}
		return fmt.Sprintf("%s = http, %s, %s, username=%s, password=%s", name, host, port, user, pass)

	case "hysteria2":
		password := optVal[string](m, "password")
		sni := optVal[string](m, "sni")
		if sni == "" {
			sni = host
		}
		return fmt.Sprintf("%s = hysteria2, %s, %s, password=%s, sni=%s, skip-cert-verify=%v",
			name, host, port, password, sni, optVal[bool](m, "skip-cert-verify"))
	// hysteria v1：Surge **不支持** v1（只有 hysteria2），旧实现把它错标成 hysteria2
	// 会让客户拿到一个协议不匹配、必然连不上的节点。这里明确不渲染，
	// 由 formatRenderTypes[FmtSurge] 记为"格式能力差异"（可在体检报告里看到，不再静默）。

	case "tuic":
		uuid := optVal[string](m, "uuid")
		password := optVal[string](m, "password")
		sni := optVal[string](m, "sni")
		if sni == "" {
			sni = host
		}
		return fmt.Sprintf("%s = tuic, %s, %s, token=%s, sni=%s, skip-cert-verify=%v",
			name, host, port, uuid+":"+password, sni, optVal[bool](m, "skip-cert-verify"))
	}
	return ""
}

// safeSurgeName 清理名称中的逗号，防止破坏 Surge 配置格式
func (s *ConfigUpdateService) safeSurgeName(name string) string {
	name = strings.ReplaceAll(name, ",", " ")
	// 逗号必须替换掉：Surge 的 [Proxy Group] 成员列表是按逗号切分的，
	// 名字里带逗号会被切成两个成员 → 一个节点就制造出"成员悬空"，整份配置失效。
	// QuantumultX / Loon 早就把逗号替换了，Surge 之前漏了。
	name = strings.ReplaceAll(name, ",", " ")
	name = strings.ReplaceAll(name, "=", ":")
	return strings.TrimSpace(name)
}

// generateSingBoxConfig 生成 Sing-Box 订阅配置 (JSON)
func (s *ConfigUpdateService) generateSingBoxConfig(proxies []*ProxyNode) string {
	type singOutbound struct {
		Type     string `json:"type"`
		Tag      string `json:"tag"`
		Server   string `json:"server,omitempty"`
		Port     int    `json:"server_port,omitempty"`
		Password string `json:"password,omitempty"`
		UUID     string `json:"uuid,omitempty"`
		Method   string `json:"method,omitempty"`
		Security string `json:"security,omitempty"`
		Flow     string `json:"flow,omitempty"`
		// socks / http 出站
		Version  string `json:"version,omitempty"`
		Username string `json:"username,omitempty"`
		// hysteria v1 出站必填（sing-box 要求 up_mbps/down_mbps）
		UpMbps   int `json:"up_mbps,omitempty"`
		DownMbps int `json:"down_mbps,omitempty"`
		// hysteria2 混淆
		Obfs *struct {
			Type     string `json:"type,omitempty"`
			Password string `json:"password,omitempty"`
		} `json:"obfs,omitempty"`
		TLS *struct {
			Enabled    bool     `json:"enabled"`
			ServerName string   `json:"server_name,omitempty"`
			Insecure   bool     `json:"insecure,omitempty"`
			ALPN       []string `json:"alpn,omitempty"`
			UTLS       *struct {
				Enabled     bool   `json:"enabled"`
				Fingerprint string `json:"fingerprint,omitempty"`
			} `json:"utls,omitempty"`
			Reality *struct {
				Enabled   bool   `json:"enabled"`
				PublicKey string `json:"public_key,omitempty"`
				ShortID   string `json:"short_id,omitempty"`
			} `json:"reality,omitempty"`
		} `json:"tls,omitempty"`
		Transport *struct {
			Type        string            `json:"type"`
			Path        string            `json:"path,omitempty"`
			Headers     map[string]string `json:"headers,omitempty"`
			ServiceName string            `json:"service_name,omitempty"`
		} `json:"transport,omitempty"`
	}

	var outbounds []singOutbound
	outbounds = append(outbounds, singOutbound{Type: "direct", Tag: "DIRECT"})
	// sing-box 要求 outbound tag 全局唯一，重名节点需加后缀去重，否则客户端解析报 duplicate tag
	seenTags := map[string]bool{"DIRECT": true}

	for _, n := range proxies {
		if n.Server == "baidu.com" {
			continue
		}
		m := s.nodeToMap(n)
		tag := n.Name
		if seenTags[tag] {
			base := tag
			i := 2
			for seenTags[fmt.Sprintf("%s-%d", base, i)] {
				i++
			}
			tag = fmt.Sprintf("%s-%d", base, i)
		}
		seenTags[tag] = true
		ob := singOutbound{Tag: tag, Server: fmt.Sprintf("%v", m["server"]), Port: n.Port}

		switch n.Type {
		case "ss":
			ob.Type = "shadowsocks"
			ob.Method = optVal[string](m, "cipher")
			ob.Password = optVal[string](m, "password")
		case "trojan":
			ob.Type = "trojan"
			ob.Password = optVal[string](m, "password")
		case "vmess":
			ob.Type = "vmess"
			ob.UUID = optVal[string](m, "uuid")
			if ob.Security = optVal[string](m, "cipher"); ob.Security == "" {
				ob.Security = "auto"
			}
		case "vless":
			ob.Type = "vless"
			ob.UUID = optVal[string](m, "uuid")
			ob.Flow = optVal[string](m, "flow")
		case "hysteria":
			// hysteria v1：sing-box 有独立的 "hysteria" 出站，**不能**当成 hysteria2
			// （旧实现把 v1 错标成 hysteria2 → 客户拿到一个协议不匹配的节点）。
			ob.Type = "hysteria"
			ob.Password = optVal[string](m, "password") // 脚本里 auth → password
			ob.UpMbps = optVal[int](m, "up")
			ob.DownMbps = optVal[int](m, "down")
		case "hysteria2":
			ob.Type = "hysteria2"
			ob.Password = optVal[string](m, "password")
			if ot := optVal[string](m, "obfs"); ot != "" {
				ob.Obfs = &struct {
					Type     string `json:"type,omitempty"`
					Password string `json:"password,omitempty"`
				}{Type: ot, Password: optVal[string](m, "obfs-password")}
			}
		case "anytls":
			// anytls 出站是 sing-box **1.12.0** 才加入的类型（官方文档 + 真内核实测，
			// 见 format_verify.go 的版本边界说明）。字段名按官方文档：
			// type / server / server_port / password + tls 块。
			//
			// 这里的"能渲染"不等于"对每个客户端都能下发"：sing-box <1.12 收到它会
			// **整份配置解码失败**（FATAL decode config: outbounds[N]: unknown outbound
			// type: anytls）。按内核版本放行由 client_capability.go 的
			// unsupportedBefore{"anytls": 1.12} 负责——低于 1.12 的 sing-box UA
			// 在过滤层就被整批剔除，走不到这里；≥1.12 的客户端拿到的则是内核真正支持的写法。
			ob.Type = "anytls"
			ob.Password = optVal[string](m, "password")
		case "socks", "socks5":
			ob.Type = "socks"
			ob.Version = "5"
			ob.Username = optVal[string](m, "uuid")
			ob.Password = optVal[string](m, "password")
		case "http":
			ob.Type = "http"
			ob.Username = optVal[string](m, "uuid")
			ob.Password = optVal[string](m, "password")
		case "tuic":
			ob.Type = "tuic"
			ob.UUID = optVal[string](m, "uuid")
			ob.Password = optVal[string](m, "password")
		default:
			continue
		}

		// TLS
		// TLS：anytls **必须**带 TLS（协议本身跑在 TLS 之上，官方 anytls:// 链接
		// 一律带 security=tls），解析器 parseAnytls 也固定置 n.TLS=true。
		if optVal[bool](m, "tls") || n.Type == "trojan" || n.Type == "tuic" || n.Type == "hysteria" || n.Type == "anytls" {
			sni := sniFromMap(m, ob.Server)
			ob.TLS = &struct {
				Enabled    bool     `json:"enabled"`
				ServerName string   `json:"server_name,omitempty"`
				Insecure   bool     `json:"insecure,omitempty"`
				ALPN       []string `json:"alpn,omitempty"`
				UTLS       *struct {
					Enabled     bool   `json:"enabled"`
					Fingerprint string `json:"fingerprint,omitempty"`
				} `json:"utls,omitempty"`
				Reality *struct {
					Enabled   bool   `json:"enabled"`
					PublicKey string `json:"public_key,omitempty"`
					ShortID   string `json:"short_id,omitempty"`
				} `json:"reality,omitempty"`
			}{Enabled: true, ServerName: sni, Insecure: optVal[bool](m, "skip-cert-verify")}
			if alpn := stringSliceFromAny(m["alpn"]); len(alpn) > 0 {
				ob.TLS.ALPN = alpn
			}
			if fingerprint := optVal[string](m, "client-fingerprint"); fingerprint != "" {
				ob.TLS.UTLS = &struct {
					Enabled     bool   `json:"enabled"`
					Fingerprint string `json:"fingerprint,omitempty"`
				}{Enabled: true, Fingerprint: fingerprint}
			}
			if realityOpts, ok := m["reality-opts"].(map[string]interface{}); ok {
				publicKey, _ := realityOpts["public-key"].(string)
				shortID, _ := realityOpts["short-id"].(string)
				if publicKey != "" {
					ob.TLS.Reality = &struct {
						Enabled   bool   `json:"enabled"`
						PublicKey string `json:"public_key,omitempty"`
						ShortID   string `json:"short_id,omitempty"`
					}{Enabled: true, PublicKey: publicKey, ShortID: shortID}
				}
			}
		}

		// Transport
		if network := optVal[string](m, "network"); network != "" && network != "tcp" {
			tr := &struct {
				Type        string            `json:"type"`
				Path        string            `json:"path,omitempty"`
				Headers     map[string]string `json:"headers,omitempty"`
				ServiceName string            `json:"service_name,omitempty"`
			}{Type: network}
			if wsOpts, ok := m["ws-opts"].(map[string]interface{}); ok {
				if p, _ := wsOpts["path"].(string); p != "" {
					tr.Path = p
				}
				if hdrs, ok := wsOpts["headers"].(map[string]interface{}); ok {
					if h, _ := hdrs["Host"].(string); h != "" {
						tr.Headers = map[string]string{"Host": h}
					}
				}
				// HTTPUpgrade 节点在 sing-box 输出格式里要写 transport.type=httpupgrade，
				// 沿用 ws 类型会被内核按普通 WebSocket 处理 → 连接失败。
				if up, _ := wsOpts["v2ray-http-upgrade"].(bool); up {
					tr.Type = "httpupgrade"
				}
			}
			if grpcOpts, ok := m["grpc-opts"].(map[string]interface{}); ok {
				if p, _ := grpcOpts["grpc-service-name"].(string); p != "" {
					tr.ServiceName = p
				}
			}
			ob.Transport = tr
		}

		outbounds = append(outbounds, ob)
	}

	result, _ := json.MarshalIndent(map[string]interface{}{"outbounds": outbounds}, "", "  ")
	return string(result)
}

// generateQuantumultXConfig 生成 Quantumult X 订阅配置
func (s *ConfigUpdateService) generateQuantumultXConfig(proxies []*ProxyNode, siteURL string) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("# %s Quantumult X Config\n", siteURL))
	sb.WriteString("[server_local]\n")

	var allNames []string
	for _, n := range proxies {
		if n.Server == "baidu.com" {
			continue
		}
		m := s.nodeToMap(n)
		name := strings.ReplaceAll(n.Name, ",", " ")
		host := fmt.Sprintf("%v", m["server"])

		switch n.Type {
		case "ss":
			cipher := optVal[string](m, "cipher")
			password := optVal[string](m, "password")
			sb.WriteString(fmt.Sprintf("shadowsocks = %s:%d, method=%s, password=%s, fast-open=false, udp-relay=false, tag=%s\n",
				host, n.Port, cipher, password, name))
			allNames = append(allNames, name)
		case "trojan":
			password := optVal[string](m, "password")
			sni := optVal[string](m, "sni")
			if sni == "" {
				sni = host
			}
			sb.WriteString(fmt.Sprintf("trojan = %s:%d, password=%s, over-tls=true, tls-host=%s, fast-open=false, udp-relay=false, tag=%s\n",
				host, n.Port, password, sni, name))
			allNames = append(allNames, name)
		case "vmess":
			uuid := optVal[string](m, "uuid")
			method := optVal[string](m, "cipher")
			if method == "" || method == "auto" {
				method = "chacha20-ietf-poly1305"
			}
			parts := []string{fmt.Sprintf("vmess = %s:%d, method=%s, password=%s", host, n.Port, method, uuid)}
			if network := optVal[string](m, "network"); network == "ws" {
				path, wsHost := wsPathAndHost(m)
				if optVal[bool](m, "tls") {
					parts = append(parts, "obfs=wss")
				} else {
					parts = append(parts, "obfs=ws")
				}
				if wsHost != "" {
					parts = append(parts, fmt.Sprintf("obfs-host=%s", wsHost))
				}
				if path != "" {
					parts = append(parts, fmt.Sprintf("obfs-uri=%s", path))
				}
			} else if optVal[bool](m, "tls") {
				sni := sniFromMap(m, host)
				parts = append(parts, "obfs=over-tls", fmt.Sprintf("obfs-host=%s", sni))
			}
			parts = append(parts, "fast-open=false", "udp-relay=false", fmt.Sprintf("tag=%s", name))
			sb.WriteString(strings.Join(parts, ", ") + "\n")
			allNames = append(allNames, name)
		case "vless":
			// 官方 sample.conf：vless 的 method 必须是 none，UUID 放在 password 字段（不是 uuid=）。
			// Reality 键名是 QX 专有的 reality-base64-pubkey / reality-hex-shortid，与 Loon/Clash
			// 的 public-key / short-id 不可互换；且官方要求 Reality 必须同时带 obfs=over-tls
			// （Reality 是替换标准 TLS，不是独立传输）。
			uuid := optVal[string](m, "uuid")
			sni := sniFromMap(m, host)
			parts := []string{fmt.Sprintf("vless = %s:%d, method=none, password=%s", host, n.Port, uuid)}
			pubKey, shortID := realityFromMap(m)
			switch {
			case pubKey != "":
				parts = append(parts, "obfs=over-tls", fmt.Sprintf("obfs-host=%s", sni),
					fmt.Sprintf("reality-base64-pubkey=%s", pubKey))
				if shortID != "" {
					parts = append(parts, fmt.Sprintf("reality-hex-shortid=%s", shortID))
				}
			case optVal[string](m, "network") == "ws":
				path, wsHost := wsPathAndHost(m)
				if optVal[bool](m, "tls") {
					parts = append(parts, "obfs=wss")
				} else {
					parts = append(parts, "obfs=ws")
				}
				if wsHost != "" {
					parts = append(parts, fmt.Sprintf("obfs-host=%s", wsHost))
				}
				if path != "" {
					parts = append(parts, fmt.Sprintf("obfs-uri=%s", path))
				}
			case optVal[bool](m, "tls"):
				parts = append(parts, "obfs=over-tls", fmt.Sprintf("obfs-host=%s", sni))
			}
			if flow := optVal[string](m, "flow"); flow != "" {
				parts = append(parts, fmt.Sprintf("vless-flow=%s", flow))
			}
			parts = append(parts, "udp-relay=false", fmt.Sprintf("tag=%s", name))
			sb.WriteString(strings.Join(parts, ", ") + "\n")
			allNames = append(allNames, name)
		case "socks5", "socks":
			// QX 的 socks5 用 username=/password= 键；TLS 走 over-tls=true + tls-host（与
			// vless/shadowsocks 的 obfs=over-tls + obfs-host 是两套风格，不可混用）。
			parts := []string{fmt.Sprintf("socks5 = %s:%d", host, n.Port)}
			if user := optVal[string](m, "username"); user != "" {
				parts = append(parts, fmt.Sprintf("username=%s", user))
			}
			if pass := optVal[string](m, "password"); pass != "" {
				parts = append(parts, fmt.Sprintf("password=%s", pass))
			}
			if optVal[bool](m, "tls") {
				parts = append(parts, "over-tls=true", fmt.Sprintf("tls-host=%s", sniFromMap(m, host)))
			}
			parts = append(parts, "udp-relay=false", fmt.Sprintf("tag=%s", name))
			sb.WriteString(strings.Join(parts, ", ") + "\n")
			allNames = append(allNames, name)
		case "http":
			parts := []string{fmt.Sprintf("http = %s:%d", host, n.Port)}
			if user := optVal[string](m, "username"); user != "" {
				parts = append(parts, fmt.Sprintf("username=%s", user))
			}
			if pass := optVal[string](m, "password"); pass != "" {
				parts = append(parts, fmt.Sprintf("password=%s", pass))
			}
			if optVal[bool](m, "tls") {
				parts = append(parts, "over-tls=true", fmt.Sprintf("tls-host=%s", sniFromMap(m, host)))
			}
			parts = append(parts, "udp-relay=false", fmt.Sprintf("tag=%s", name))
			sb.WriteString(strings.Join(parts, ", ") + "\n")
			allNames = append(allNames, name)
		case "anytls":
			// QX 于官方 sample.conf 新增 anytls，TLS 用 over-tls/tls-host 风格。
			parts := []string{fmt.Sprintf("anytls = %s:%d, password=%s", host, n.Port, optVal[string](m, "password"))}
			parts = append(parts, "over-tls=true", fmt.Sprintf("tls-host=%s", sniFromMap(m, host)), "udp-relay=true")
			parts = append(parts, fmt.Sprintf("tag=%s", name))
			sb.WriteString(strings.Join(parts, ", ") + "\n")
			allNames = append(allNames, name)
		}
	}

	sb.WriteString("\n[policy]\n")
	if len(allNames) > 0 {
		sb.WriteString(fmt.Sprintf("static=🚀 节点选择, %s, img-url=system\n", strings.Join(allNames, ", ")))
		sb.WriteString(fmt.Sprintf("available=♻️ 自动选择, %s, img-url=bolt.circle\n", strings.Join(allNames, ", ")))
	}

	sb.WriteString("\n[filter_remote]\n")
	sb.WriteString("https://raw.githubusercontent.com/KOP-XIAO/QuantumultX/master/Filter/ChinaGlobal.list, tag=ChinaGlobal, force-policy=DIRECT, enabled=true\n")
	return sb.String()
}

// generateLoonConfig 生成 Loon 订阅配置
func (s *ConfigUpdateService) generateLoonConfig(proxies []*ProxyNode, siteURL string) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("# %s Loon Config\n", siteURL))
	sb.WriteString("[Proxy]\n")

	for _, n := range proxies {
		if n.Server == "baidu.com" {
			continue
		}
		m := s.nodeToMap(n)
		name := strings.ReplaceAll(n.Name, ",", " ")
		host := fmt.Sprintf("%v", m["server"])

		switch n.Type {
		case "ss":
			cipher := optVal[string](m, "cipher")
			password := optVal[string](m, "password")
			sb.WriteString(fmt.Sprintf("%s = Shadowsocks,%s,%d,%s,\"%s\"\n", name, host, n.Port, cipher, password))
		case "trojan":
			password := optVal[string](m, "password")
			sni := optVal[string](m, "sni")
			if sni == "" {
				sni = host
			}
			sb.WriteString(fmt.Sprintf("%s = trojan,%s,%d,\"%s\",tls-name=%s\n", name, host, n.Port, password, sni))
		case "vmess":
			uuid := optVal[string](m, "uuid")
			method := optVal[string](m, "cipher")
			if method == "" || method == "auto" {
				method = "chacha20-ietf-poly1305"
			}
			parts := []string{fmt.Sprintf("%s = vmess,%s,%d,%s,\"%s\",over-tls=%t", name, host, n.Port, method, uuid, optVal[bool](m, "tls"))}
			sni := sniFromMap(m, "")
			if optVal[bool](m, "tls") && sni != "" {
				parts = append(parts, fmt.Sprintf("tls-name=%s", sni))
			}
			if network := optVal[string](m, "network"); network == "ws" {
				path, wsHost := wsPathAndHost(m)
				parts = append(parts, "transport=ws")
				if path != "" {
					parts = append(parts, fmt.Sprintf("path=%s", path))
				}
				if wsHost != "" {
					parts = append(parts, fmt.Sprintf("host=%s", wsHost))
				}
			} else {
				parts = append(parts, "transport=tcp")
			}
			sb.WriteString(strings.Join(parts, ",") + "\n")
		case "hysteria2":
			// Loon 官方定义：Hysteria2,host,port,"password",sni=...（密码是位置参数且必须加引号，
			// 不是 password= 键值对）。
			sb.WriteString(fmt.Sprintf("%s = hysteria2,%s,%d,\"%s\",sni=%s,skip-cert-verify=%t\n",
				name, host, n.Port, optVal[string](m, "password"), sniFromMap(m, host), optVal[bool](m, "skip-cert-verify")))
		case "vless":
			// Loon 的 VLESS **没有加密方式字段**（那是 VMess 的），照抄 VMess 会多一个字段导致解析失败。
			// Reality 键名是 public-key（带引号）/ short-id（不带引号）。
			uuid := optVal[string](m, "uuid")
			parts := []string{fmt.Sprintf("%s = vless,%s,%d,\"%s\"", name, host, n.Port, uuid)}
			network := optVal[string](m, "network")
			if network == "ws" {
				path, wsHost := wsPathAndHost(m)
				parts = append(parts, "transport=ws")
				if path != "" {
					parts = append(parts, fmt.Sprintf("path=%s", path))
				}
				if wsHost != "" {
					parts = append(parts, fmt.Sprintf("host=%s", wsHost))
				}
			} else {
				parts = append(parts, "transport=tcp")
			}
			pubKey, shortID := realityFromMap(m)
			if flow := optVal[string](m, "flow"); flow != "" {
				parts = append(parts, fmt.Sprintf("flow=%s", flow))
			}
			if pubKey != "" {
				parts = append(parts, fmt.Sprintf("public-key=\"%s\"", pubKey))
				if shortID != "" {
					parts = append(parts, fmt.Sprintf("short-id=%s", shortID))
				}
			}
			if optVal[bool](m, "tls") || pubKey != "" {
				parts = append(parts, "over-tls=true")
			}
			if sni := sniFromMap(m, ""); sni != "" {
				parts = append(parts, fmt.Sprintf("sni=%s", sni))
			}
			parts = append(parts, fmt.Sprintf("skip-cert-verify=%t", optVal[bool](m, "skip-cert-verify")))
			sb.WriteString(strings.Join(parts, ",") + "\n")
		case "socks5", "socks":
			// Loon 的 socks5：用户名/密码是位置参数（第 4、5 位），不是 key=value。
			parts := []string{fmt.Sprintf("%s = socks5,%s,%d", name, host, n.Port)}
			user, pass := optVal[string](m, "username"), optVal[string](m, "password")
			if user != "" || pass != "" {
				parts = append(parts, user, fmt.Sprintf("\"%s\"", pass))
			}
			if optVal[bool](m, "tls") {
				parts = append(parts, "over-tls=true")
			}
			if sni := sniFromMap(m, ""); sni != "" {
				parts = append(parts, fmt.Sprintf("sni=%s", sni))
			}
			parts = append(parts, fmt.Sprintf("skip-cert-verify=%t", optVal[bool](m, "skip-cert-verify")))
			sb.WriteString(strings.Join(parts, ",") + "\n")
		case "http":
			// Loon：http 的 TLS 是把类型关键字换成 https（不是 over-tls=true），官方与 Sub-Store 双印证。
			typ := "http"
			if optVal[bool](m, "tls") {
				typ = "https"
			}
			parts := []string{fmt.Sprintf("%s = %s,%s,%d", name, typ, host, n.Port)}
			user, pass := optVal[string](m, "username"), optVal[string](m, "password")
			if user != "" || pass != "" {
				parts = append(parts, user, fmt.Sprintf("\"%s\"", pass))
			}
			if sni := sniFromMap(m, ""); sni != "" {
				parts = append(parts, fmt.Sprintf("sni=%s", sni))
			}
			parts = append(parts, fmt.Sprintf("skip-cert-verify=%t", optVal[bool](m, "skip-cert-verify")))
			sb.WriteString(strings.Join(parts, ",") + "\n")
		case "anytls":
			// Loon 官方定义：AnyTLS,host,port,"password",sni=...（Reality 用 public-key/short-id 开启）。
			parts := []string{fmt.Sprintf("%s = anytls,%s,%d,\"%s\"", name, host, n.Port, optVal[string](m, "password"))}
			if sni := sniFromMap(m, ""); sni != "" {
				parts = append(parts, fmt.Sprintf("sni=%s", sni))
			}
			pubKey, shortID := realityFromMap(m)
			if pubKey != "" {
				parts = append(parts, fmt.Sprintf("public-key=\"%s\"", pubKey))
				if shortID != "" {
					parts = append(parts, fmt.Sprintf("short-id=%s", shortID))
				}
			}
			parts = append(parts, fmt.Sprintf("skip-cert-verify=%t", optVal[bool](m, "skip-cert-verify")))
			sb.WriteString(strings.Join(parts, ",") + "\n")
		}
	}

	sb.WriteString("\n[Remote Rule]\n")
	sb.WriteString("https://raw.githubusercontent.com/Loyalsoldier/loon-rules/release/reject.list, tag=Reject, policy=REJECT, enabled=true\n")
	sb.WriteString("https://raw.githubusercontent.com/Loyalsoldier/loon-rules/release/proxy.list, tag=Proxy, policy=Proxy, enabled=true\n")
	sb.WriteString("https://raw.githubusercontent.com/Loyalsoldier/loon-rules/release/direct.list, tag=Direct, policy=DIRECT, enabled=true\n")
	return sb.String()
}

var unescapeUnicodeRe = regexp.MustCompile(`\\U([0-9A-Fa-f]{8})`)

func unescapeUnicode(s string) string {
	return unescapeUnicodeRe.ReplaceAllStringFunc(s, func(m string) string {
		if cp, err := strconv.ParseInt(m[2:], 16, 64); err == nil {
			return string(utils.MustSafeInt64ToRune(cp))
		}
		return m
	})
}

func (s *ConfigUpdateService) logSeparator() {
	s.log("INFO", "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━")
}

// maxNodeValidationLogs node_validation_logs 保留的最大条数（默认值）。
// 可用环境变量 MF_NODE_VALIDATION_LOG_KEEP 或 system_configs
// (category=config_update, key=node_validation_log_keep) 覆盖，见 nodeValidationLogKeep。
const maxNodeValidationLogs = 20000

// nodeValidationLogKeep 返回校验日志保留条数，优先级：
//  1. 环境变量 MF_NODE_VALIDATION_LOG_KEEP（正整数）
//  2. system_configs: category=config_update, key=node_validation_log_keep
//  3. 默认 maxNodeValidationLogs
//
// 可配置化是为了让"为排查事故临时调大保留量"不必改代码重新发版。
func (s *ConfigUpdateService) nodeValidationLogKeep() int {
	if v := strings.TrimSpace(os.Getenv("MF_NODE_VALIDATION_LOG_KEEP")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
		s.warnf("MF_NODE_VALIDATION_LOG_KEEP=%q 不是正整数，回退默认 %d", v, maxNodeValidationLogs)
	}
	if s != nil && s.db != nil {
		var cfg models.SystemConfig
		if err := s.db.Where("category = ? AND key = ?", configCategory, "node_validation_log_keep").First(&cfg).Error; err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(cfg.Value)); err == nil && n > 0 {
				return n
			}
		}
	}
	return maxNodeValidationLogs
}

// pruneNodeValidationLogs 只保留最近 keep 条校验日志（按 id 倒序），避免表无限增长。
// 只删日志，绝不触碰节点数据。
func (s *ConfigUpdateService) pruneNodeValidationLogs(keep int) {
	if s.db == nil || keep <= 0 {
		return
	}
	// 不再先 COUNT(*)：那是 node_validation_logs（最大表之一）上的无条件全表聚合，
	// 而下面的 OFFSET 查询本身就能回答"是否超出保留条数"（取不到即为不足）。
	var cutoff struct{ ID uint }
	if err := s.db.Model(&models.NodeValidationLog{}).
		Select("id").Order("id DESC").Offset(keep - 1).Limit(1).Scan(&cutoff).Error; err != nil || cutoff.ID == 0 {
		return
	}
	res := s.db.Where("id < ?", cutoff.ID).Delete(&models.NodeValidationLog{})
	if res.Error == nil && res.RowsAffected > 0 {
		logf("已清理 %d 条历史节点校验日志（保留最近 %d 条）", res.RowsAffected, keep)
	}
}
