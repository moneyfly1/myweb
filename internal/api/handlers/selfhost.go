package handlers

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"cboard-go/internal/core/database"
	"cboard-go/internal/models"
	"cboard-go/internal/services/config_update"
	"cboard-go/internal/services/selfhost"
	"cboard-go/internal/utils"

	"cboard-go/internal/services/activity"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"log"
)

// ============================================================
// 自建节点（一键部署）相关 API
// ============================================================

// CreateSelfHostNode 管理员创建一个自建节点占位记录，返回安装命令。
// POST /admin/nodes/selfhost
func CreateSelfHostNode(c *gin.Context) {
	var req struct {
		Name     string `json:"name" binding:"required"`
		Protocol string `json:"protocol" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "请填写节点名称和协议", err)
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		utils.ErrorResponse(c, http.StatusBadRequest, "节点名称不能为空", nil)
		return
	}
	if len([]rune(name)) > 100 {
		utils.ErrorResponse(c, http.StatusBadRequest, "节点名称过长", nil)
		return
	}

	db := database.GetDB()
	node, installID, _, err := selfhost.CreateRecord(db, name, req.Protocol, "", 0, "")
	if err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "创建自建节点失败: "+err.Error(), err)
		return
	}

	// 安装命令：一行 curl 管道到 bash（脚本由 /api/v1/agent/install.sh 动态生成）
	panelBase := resolvePanelBaseURL(c)
	installScriptURL := panelBase + "/api/v1/agent/install.sh?install_id=" + installID
	installCmd := "bash <(curl -fsSL '" + installScriptURL + "')"

	// 保存安装命令到节点记录（供管理端查看）
	db.Model(node).Update("install_cmd", installCmd)

	utils.CreateAuditLogSimple(c, "create_selfhost_node", "node", node.ID,
		"管理员操作: 创建自建节点 "+name+"（协议 "+selfhost.ProtocolDisplay(req.Protocol)+"）")

	utils.SuccessResponse(c, http.StatusCreated, "自建节点已创建，请复制安装命令到您的服务器执行", gin.H{
		"node":               node,
		"install_id":         installID,
		"install_cmd":        installCmd,
		"install_script_url": installScriptURL,
		"protocol_display":   selfhost.ProtocolDisplay(req.Protocol),
		"expires_at":         node.InstallExpiresAt,
	})
}

// GetSelfHostNodeStatus 查询自建节点的安装/在线状态。
// GET /admin/nodes/selfhost/:id
func GetSelfHostNodeStatus(c *gin.Context) {
	db := database.GetDB()
	var node models.CustomNode
	if err := db.First(&node, c.Param("id")).Error; err != nil {
		utils.ErrorResponse(c, http.StatusNotFound, "节点不存在", err)
		return
	}
	if !node.SelfHosted {
		utils.ErrorResponse(c, http.StatusBadRequest, "该节点不是自建节点", nil)
		return
	}

	utils.SuccessResponse(c, http.StatusOK, "", gin.H{
		"id":                    node.ID,
		"name":                  node.Name,
		"status":                node.Status,
		"self_hosted":           true,
		"protocol":              node.SelfHostProtocol,
		"protocol_display":      selfhost.ProtocolDisplay(node.SelfHostProtocol),
		"install_id":            node.InstallID,
		"install_cmd":           node.InstallCmd,
		"install_expires_at":    node.InstallExpiresAt,
		"last_heartbeat_at":     node.LastHeartbeatAt,
		"is_active":             node.IsActive,
		"traffic_up":            node.TrafficUp,
		"traffic_down":          node.TrafficDown,
		"traffic_updated_at":    node.TrafficUpdatedAt,
		"traffic_limit_enabled": node.TrafficLimitEnabled,
		"traffic_limit_bytes":   node.TrafficLimitBytes,
		"domain":                node.Domain,
		"port":                  node.Port,
		"deploy_mode":           node.DeployMode,
		"core_type":             node.CoreType,
		"ssh_host":              node.SSHHost,
		"ssh_port":              node.SSHPort,
		"ssh_user":              node.SSHUser,
		"link":                  extractNodeLink(node),
	})
}

// GetSelfHostNodes 管理端自建节点视图列表（分页）。
// GET /admin/nodes/selfhost?page=1&page_size=20
func GetSelfHostNodes(c *gin.Context) {
	db := database.GetDB()

	p := utils.ParsePagination(c)
	page, pageSize := p.Page, p.Size

	query := db.Model(&models.CustomNode{}).Where("self_hosted = ?", true)

	// 搜索：节点名 / 域名 / VPS 地址 / 协议（与其他管理列表一致的关键词搜索）
	if q := strings.TrimSpace(c.Query("q")); q != "" {
		like := "%" + strings.ToLower(q) + "%"
		query = query.Where(
			"LOWER(name) LIKE ? OR LOWER(domain) LIKE ? OR LOWER(ssh_host) LIKE ? OR LOWER(self_host_protocol) LIKE ?",
			like, like, like, like)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "获取自建节点列表失败", err)
		return
	}

	var nodes []models.CustomNode
	if err := query.Order("created_at DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&nodes).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "获取自建节点列表失败", err)
		return
	}

	list := make([]gin.H, 0, len(nodes))
	for i := range nodes {
		n := nodes[i]
		list = append(list, gin.H{
			"id":                    n.ID,
			"name":                  n.Name,
			"status":                n.Status,
			"protocol":              n.SelfHostProtocol,
			"protocol_display":      selfhost.ProtocolDisplay(n.SelfHostProtocol),
			"install_id":            n.InstallID,
			"install_cmd":           n.InstallCmd,
			"install_expires_at":    n.InstallExpiresAt,
			"last_heartbeat_at":     n.LastHeartbeatAt,
			"is_active":             n.IsActive,
			"traffic_up":            n.TrafficUp,
			"traffic_down":          n.TrafficDown,
			"traffic_updated_at":    n.TrafficUpdatedAt,
			"traffic_limit_enabled": n.TrafficLimitEnabled,
			"traffic_limit_bytes":   n.TrafficLimitBytes,
			"domain":                n.Domain,
			"port":                  n.Port,
			"deploy_mode":           n.DeployMode,
			"core_type":             n.CoreType,
			"ssh_host":              n.SSHHost,
			"ssh_port":              n.SSHPort,
			"ssh_user":              n.SSHUser,
			"link":                  extractNodeLink(n),
			"created_at":            n.CreatedAt,
		})
	}

	utils.SuccessResponse(c, http.StatusOK, "", gin.H{
		"list":  list,
		"total": total,
		"page":  page,
		"size":  pageSize,
	})
}

// GetSavedSelfHostVPS 管理端"已保存的 VPS"档案列表：按 ssh_host+ssh_port 去重，
// 聚合每台 VPS 的上次部署信息（域名、协议列表、节点数、密码状态），供二次搭建一键调用。
// GET /admin/custom-nodes/selfhost/saved-vps
func GetSavedSelfHostVPS(c *gin.Context) {
	db := database.GetDB()
	var nodes []models.CustomNode
	if err := db.Where("self_hosted = ? AND ssh_host != ? AND status != ?", true, "", selfhost.StatusCanceled).
		Order("created_at DESC").Find(&nodes).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "获取已保存VPS失败", err)
		return
	}

	type vpsProfile struct {
		Key          string     `json:"key"`
		SSHHost      string     `json:"ssh_host"`
		SSHPort      int        `json:"ssh_port"`
		SSHUser      string     `json:"ssh_user"`
		Domain       string     `json:"domain"`
		DeployMode   string     `json:"deploy_mode"`
		ProtocolList []string   `json:"protocol_list"` // 上次部署的协议（多协议）
		Protocol     string     `json:"protocol"`      // 单协议时的协议
		NodeName     string     `json:"node_name"`     // 上次节点名（主节点）
		NodeID       uint       `json:"node_id"`       // 引用节点（有加密密码，供 saved_ssh_id 用）
		HasPassword  bool       `json:"has_password"`
		NodeCount    int        `json:"node_count"`   // 该 VPS 上的自建节点数
		MainNodeID   uint       `json:"main_node_id"` // 主节点 id（multi 模式）
		CreatedAt    *time.Time `json:"created_at,omitempty"`
	}

	profiles := make(map[string]*vpsProfile)
	order := make([]string, 0, len(nodes))
	for i := range nodes {
		n := nodes[i]
		key := fmt.Sprintf("%s:%d", n.SSHHost, n.SSHPort)
		p, exists := profiles[key]
		if !exists {
			p = &vpsProfile{
				Key:         key,
				SSHHost:     n.SSHHost,
				SSHPort:     n.SSHPort,
				SSHUser:     n.SSHUser,
				HasPassword: n.SSHPasswordEnc != "",
			}
			profiles[key] = p
			order = append(order, key)
		}
		p.NodeCount++
		// 记录主节点/最新节点的域名与协议信息（展示用）
		if n.DeployMode != "" || (p.Domain == "" && n.Domain != "") {
			p.Domain = n.Domain
			p.DeployMode = n.DeployMode
			if n.ProtocolList != "" {
				p.ProtocolList = strings.Split(n.ProtocolList, ",")
			}
			p.Protocol = n.SelfHostProtocol
			p.NodeName = n.Name
			if n.DeployMode != "" {
				p.MainNodeID = n.ID
			}
			p.CreatedAt = &n.CreatedAt
		}
		// NodeID 必须指向「有加密密码」的节点（供 saved_ssh_id 免密部署用）：
		// 优先主节点，其次任意有密码节点；若该 VPS 完全没有密码节点，NodeID 保持 0。
		if n.SSHPasswordEnc != "" {
			p.HasPassword = true
			if p.NodeID == 0 || (n.DeployMode != "" && p.NodeID != n.ID) {
				p.NodeID = n.ID
			}
		}
	}

	list := make([]*vpsProfile, 0, len(order))
	for _, key := range order {
		list = append(list, profiles[key])
	}

	utils.SuccessResponse(c, http.StatusOK, "", gin.H{
		"list":  list,
		"total": len(list),
	})
}

// deleteSavedSelfHostVPSByHost 删除某台 VPS 的「已保存的 VPS」档案。
//
//	deleteNodes=false：只清除该 VPS 上自建节点保存的 SSH 凭据（档案消失，节点保留）；
//	deleteNodes=true ：连同该 VPS 上的自建节点一起删除（解除用户分配、清缓存）。
//
// 返回 (受影响的节点数, 受影响用户ID列表, error)；未找到节点时返回 gorm.ErrRecordNotFound。
func deleteSavedSelfHostVPSByHost(db *gorm.DB, host string, port int, deleteNodes bool) (int, []uint, error) {
	var nodes []models.CustomNode
	if err := db.Where("self_hosted = ? AND ssh_host = ? AND ssh_port = ?", true, host, port).Find(&nodes).Error; err != nil {
		return 0, nil, err
	}
	if len(nodes) == 0 {
		return 0, nil, gorm.ErrRecordNotFound
	}
	ids := make([]uint, 0, len(nodes))
	for _, n := range nodes {
		ids = append(ids, n.ID)
	}

	if deleteNodes {
		var affectedUserIDs []uint
		db.Model(&models.UserCustomNode{}).Where("custom_node_id IN ?", ids).Pluck("user_id", &affectedUserIDs)
		if err := db.Where("custom_node_id IN ?", ids).Delete(&models.UserCustomNode{}).Error; err != nil {
			return 0, nil, err
		}
		if err := db.Where("id IN ?", ids).Delete(&models.CustomNode{}).Error; err != nil {
			return 0, nil, err
		}
		for _, uid := range affectedUserIDs {
			clearUserCustomNodeCache(uid)
			resetSpecialNodeFieldsIfNoCustomNodes(db, uid)
		}
		clearNodeCaches()
		return len(ids), affectedUserIDs, nil
	}

	// 仅清除保存的 SSH 档案（保留节点及其运行状态）
	updates := map[string]interface{}{
		"ssh_host":         "",
		"ssh_port":         22,
		"ssh_user":         "",
		"ssh_password_enc": "",
	}
	if err := db.Model(&models.CustomNode{}).Where("id IN ?", ids).Updates(updates).Error; err != nil {
		return 0, nil, err
	}
	clearNodeCaches()
	return len(ids), nil, nil
}

// DeleteSavedSelfHostVPS 删除「已保存的 VPS」档案（单台）。
//
//	DELETE /admin/custom-nodes/selfhost/saved-vps?ssh_host=1.2.3.4&ssh_port=22&delete_nodes=true|false
//
// delete_nodes=false（默认）：只清除保存的 SSH 凭据并移除档案（节点保留、继续运行）；
// delete_nodes=true：连同该 VPS 上的自建节点一起删除（解除用户分配、节点从订阅消失，不可恢复）。
func DeleteSavedSelfHostVPS(c *gin.Context) {
	host := strings.TrimSpace(c.Query("ssh_host"))
	port, _ := strconv.Atoi(c.Query("ssh_port"))
	if port <= 0 {
		port = 22
	}
	if host == "" {
		utils.ErrorResponse(c, http.StatusBadRequest, "缺少 ssh_host", nil)
		return
	}
	deleteNodes := c.Query("delete_nodes") == "true" || c.Query("delete_nodes") == "1"

	deleted, userIDs, err := deleteSavedSelfHostVPSByHost(database.GetDB(), host, port, deleteNodes)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			utils.ErrorResponse(c, http.StatusNotFound, "未找到该 VPS 对应的自建节点或档案", nil)
			return
		}
		utils.ErrorResponse(c, http.StatusInternalServerError, "删除失败: "+err.Error(), err)
		return
	}
	if deleteNodes {
		utils.CreateAuditLogSimple(c, "delete_saved_selfhost_vps", "custom_node", 0,
			fmt.Sprintf("管理员操作: 删除已保存的 VPS %s:%d 及其 %d 个自建节点（解除 %d 个用户分配）", host, port, deleted, len(userIDs)))
		utils.SuccessResponse(c, http.StatusOK, fmt.Sprintf("已删除该 VPS 及 %d 个自建节点", deleted), gin.H{"deleted_nodes": deleted})
		return
	}
	utils.CreateAuditLogSimple(c, "delete_saved_selfhost_vps_profile", "custom_node", 0,
		fmt.Sprintf("管理员操作: 清除已保存的 VPS 档案 %s:%d（保留 %d 个自建节点）", host, port, deleted))
	utils.SuccessResponse(c, http.StatusOK, fmt.Sprintf("已清除该 VPS 的保存档案（%d 个节点保留）", deleted), gin.H{"kept_nodes": deleted})
}

// BatchDeleteSavedSelfHostVPS 批量删除「已保存的 VPS」档案。
//
//	POST /admin/custom-nodes/selfhost/saved-vps/batch-delete
//	body: {"vps":[{"ssh_host":"1.2.3.4","ssh_port":22},...],"delete_nodes":false}
func BatchDeleteSavedSelfHostVPS(c *gin.Context) {
	var req struct {
		VPS []struct {
			SSHHost string `json:"ssh_host"`
			SSHPort int    `json:"ssh_port"`
		} `json:"vps" binding:"required"`
		DeleteNodes bool `json:"delete_nodes"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.VPS) == 0 {
		utils.ErrorResponse(c, http.StatusBadRequest, "请选择要删除的 VPS", err)
		return
	}
	db := database.GetDB()
	totalNodes, totalUsers, failed := 0, 0, 0
	var done []string
	for _, v := range req.VPS {
		host := strings.TrimSpace(v.SSHHost)
		port := v.SSHPort
		if port <= 0 {
			port = 22
		}
		if host == "" {
			failed++
			continue
		}
		n, uids, err := deleteSavedSelfHostVPSByHost(db, host, port, req.DeleteNodes)
		if err != nil {
			failed++
			continue
		}
		totalNodes += n
		totalUsers += len(uids)
		done = append(done, fmt.Sprintf("%s:%d", host, port))
	}
	action := "仅清除档案"
	if req.DeleteNodes {
		action = "删除档案及节点"
	}
	utils.CreateAuditLogSimple(c, "batch_delete_saved_selfhost_vps", "custom_node", 0,
		fmt.Sprintf("管理员操作: 批量%s %d 台 VPS [%s]，涉及 %d 个自建节点、%d 个用户分配", action, len(done), strings.Join(done, ","), totalNodes, totalUsers))
	if len(done) == 0 {
		utils.ErrorResponse(c, http.StatusNotFound, "所选 VPS 未找到对应的自建节点或档案", nil)
		return
	}
	msg := fmt.Sprintf("已处理 %d 台 VPS", len(done))
	if req.DeleteNodes {
		msg += fmt.Sprintf("，删除 %d 个自建节点", totalNodes)
	} else {
		msg += fmt.Sprintf("，保留 %d 个自建节点", totalNodes)
	}
	if failed > 0 {
		msg += fmt.Sprintf("（%d 台未找到/失败）", failed)
	}
	utils.SuccessResponse(c, http.StatusOK, msg, gin.H{"vps": len(done), "nodes": totalNodes, "failed": failed})
}

// GET /api/v1/agent/install.sh?install_id=xxx
func AgentInstallScript(c *gin.Context) {
	installID := strings.TrimSpace(c.Query("install_id"))
	if installID == "" {
		c.String(http.StatusBadRequest, "missing install_id")
		return
	}

	db := database.GetDB()
	node, err := selfhost.GetByInstallID(db, installID)
	if err != nil {
		c.String(http.StatusNotFound, "install_id not found")
		return
	}
	if node.Status == selfhost.StatusCanceled || node.Status == selfhost.StatusExpired {
		c.String(http.StatusGone, "install token expired or canceled")
		return
	}
	if node.InstallExpiresAt != nil && time.Now().After(*node.InstallExpiresAt) {
		c.String(http.StatusGone, "install token expired")
		return
	}
	if node.Status == selfhost.StatusOnline && node.Config != "" {
		c.String(http.StatusGone, "node already installed")
		return
	}

	panelBase := resolvePanelBaseURL(c)
	script, err := selfhost.BuildInstallScript(selfhost.ScriptConfig{
		PanelBaseURL: panelBase,
		InstallID:    node.InstallID,
		Token:        node.InstallToken,
		Protocol:     node.SelfHostProtocol,
		NodeName:     node.Name,
		MirrorURLs:   selfhost.DefaultMirrorURLs(),
		GeneratedAt:  time.Now(),
	})
	if err != nil {
		c.String(http.StatusInternalServerError, "script generation failed: "+err.Error())
		return
	}

	c.Header("Content-Type", "text/plain; charset=utf-8")
	c.Header("Cache-Control", "no-store")
	c.String(http.StatusOK, "%s", script)
}

// AgentReport 处理 agent 安装完成后的回传（无鉴权，凭 install_id+token）。
// POST /api/v1/agent/report
func AgentReport(c *gin.Context) {
	var req struct {
		InstallID string `json:"install_id"`
		Token     string `json:"token"`
		Link      string `json:"link"`
		ServerIP  string `json:"server_ip"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "参数错误", err)
		return
	}
	if req.InstallID == "" || req.Token == "" {
		utils.ErrorResponse(c, http.StatusBadRequest, "install_id 和 token 不能为空", nil)
		return
	}

	db := database.GetDB()
	node, err := selfhost.GetByInstallID(db, req.InstallID)
	if err != nil {
		utils.ErrorResponse(c, http.StatusNotFound, "自建节点不存在", err)
		return
	}
	if err := selfhost.VerifyToken(node, req.Token); err != nil {
		utils.ErrorResponse(c, http.StatusForbidden, "令牌无效或已过期", err)
		return
	}

	fresh, err := selfhost.ReportNode(db, node, req.Link, req.ServerIP)
	if err != nil {
		if err == selfhost.ErrAlreadyReport {
			utils.ErrorResponse(c, http.StatusConflict, "该节点已完成安装回传", err)
			return
		}
		utils.ErrorResponse(c, http.StatusBadRequest, "节点回传失败: "+err.Error(), err)
		return
	}

	utils.CreateAuditLogSimple(c, "report_selfhost_node", "node", fresh.ID,
		"自建节点回传成功: "+fresh.Name+"（"+fresh.Protocol+"）")

	utils.SuccessResponse(c, http.StatusOK, "节点回传成功", gin.H{
		"node_id":   fresh.ID,
		"name":      fresh.Name,
		"type":      fresh.Protocol,
		"is_active": fresh.IsActive,
	})
}

// AgentReportBatch 处理多协议部署的批量回传：一次上报多个协议链接，
// 第一个协议更新主记录，其余协议各自新建节点记录（共享 SSH 信息与流量视图）。
// POST /api/v1/agent/report-batch
func AgentReportBatch(c *gin.Context) {
	var req struct {
		InstallID string   `json:"install_id"`
		Token     string   `json:"token"`
		Links     []string `json:"links"`
		ServerIP  string   `json:"server_ip"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "参数错误", err)
		return
	}
	if req.InstallID == "" || req.Token == "" {
		utils.ErrorResponse(c, http.StatusBadRequest, "install_id 和 token 不能为空", nil)
		return
	}
	if len(req.Links) == 0 {
		utils.ErrorResponse(c, http.StatusBadRequest, "links 不能为空", nil)
		return
	}

	db := database.GetDB()
	mainNode, err := selfhost.GetByInstallID(db, req.InstallID)
	if err != nil {
		utils.ErrorResponse(c, http.StatusNotFound, "自建节点不存在", err)
		return
	}
	if err := selfhost.VerifyToken(mainNode, req.Token); err != nil {
		utils.ErrorResponse(c, http.StatusForbidden, "令牌无效或已过期", err)
		return
	}

	created := make([]gin.H, 0, len(req.Links))
	var firstErr error

	for i, link := range req.Links {
		link = strings.TrimSpace(link)
		if link == "" {
			continue
		}
		// links[0] 是主节点自己的链接：主节点未回传时激活它，已回传则跳过（避免重复）
		if i == 0 {
			if mainNode.Status != selfhost.StatusOnline {
				fresh, err := selfhost.ReportNode(db, mainNode, link, req.ServerIP)
				if err != nil {
					firstErr = err
					continue
				}
				created = append(created, gin.H{"node_id": fresh.ID, "name": fresh.Name, "type": fresh.Protocol})
			}
			continue
		}

		parsed, err := config_update.ParseNodeLink(link)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("链接 %d 解析失败: %w", i+1, err)
			}
			continue
		}
		// 按链接顺序匹配主节点 protocol_list，取完整协议标识（区分 vless-ws / vless-reality 等同类型协议）。
		// links[0] 是主节点自己的链接（协议=plist[0]），子节点 links[i] 对应 plist[i]。
		protoKey := ""
		if mainNode.ProtocolList != "" {
			plist := strings.Split(mainNode.ProtocolList, ",")
			if i >= 0 && i < len(plist) {
				protoKey = strings.TrimSpace(plist[i])
			}
		}
		if protoKey == "" {
			protoKey = parsed.Type
		}
		// 去重：同 install_id + 完整协议标识 已存在时，
		//   · 该记录是**重装留下的占位**（status=pending 或 config 为空）→ 用本次回传覆盖；
		//   · 已有完整配置 → 跳过（避免重复回传创建重复子节点）。
		//
		// 为什么必须覆盖：复用节点重装（redeploy）时 prepareSelfHostNodeForDeploy 会把
		// 全部同 install_id 的节点置为 pending 并清空 config，随后脚本回传。
		// 旧逻辑一律按「已存在」跳过 → 回传返回 400「没有成功回传任何节点」，
		// 节点被心跳标成 online 但 config 永远为空，面板点「查看链接/编辑」就会提示
		// 「无法生成链接: 配置格式错误或协议不支持」。
		var existing models.CustomNode
		if err := db.Where("install_id = ? AND self_host_protocol = ? AND self_hosted = ?",
			req.InstallID, protoKey, true).First(&existing).Error; err == nil {
			if existing.Status != selfhost.StatusPending && existing.Config != "" {
				if firstErr == nil {
					firstErr = fmt.Errorf("协议 %s 已存在（跳过重复回传）", protoKey)
				}
				continue
			}
			if req.ServerIP != "" && (parsed.Server == "" || parsed.Server == "127.0.0.1" || parsed.Server == "0.0.0.0") {
				parsed.Server = strings.TrimSpace(req.ServerIP)
			}
			cfgJSON, _ := json.Marshal(parsed)
			if err := db.Model(&models.CustomNode{}).Where("id = ?", existing.ID).Updates(map[string]interface{}{
				"config":    string(cfgJSON),
				"protocol":  parsed.Type,
				"domain":    parsed.Server,
				"port":      parsed.Port,
				"status":    selfhost.StatusOnline,
				"is_active": true,
				"name":      fmt.Sprintf("%s-%s", mainNode.Name, strings.ToUpper(protoKey)),
				"ssh_host":  mainNode.SSHHost,
				"ssh_port":  mainNode.SSHPort,
				"ssh_user":  mainNode.SSHUser,
			}).Error; err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			created = append(created, gin.H{"node_id": existing.ID, "name": existing.Name, "type": parsed.Type, "reused": true})
			continue
		}
		if req.ServerIP != "" && (parsed.Server == "" || parsed.Server == "127.0.0.1" || parsed.Server == "0.0.0.0") {
			parsed.Server = strings.TrimSpace(req.ServerIP)
		}
		cfgJSON, _ := json.Marshal(parsed)
		protoLabel := strings.ToUpper(protoKey)
		sub := models.CustomNode{
			Name:             fmt.Sprintf("%s-%s", mainNode.Name, protoLabel),
			DisplayName:      fmt.Sprintf("%s-%s", mainNode.Name, protoLabel),
			Protocol:         parsed.Type,
			Domain:           parsed.Server,
			Port:             parsed.Port,
			Config:           string(cfgJSON),
			Status:           selfhost.StatusOnline,
			IsActive:         true,
			Source:           "selfhost",
			SelfHosted:       true,
			SelfHostProtocol: protoKey,
			InstallID:        req.InstallID,
			SSHHost:          mainNode.SSHHost,
			SSHPort:          mainNode.SSHPort,
			SSHUser:          mainNode.SSHUser,
			SSHPasswordEnc:   mainNode.SSHPasswordEnc,
			// 子节点不标记 multi（主节点才标记），GetByInstallID 据此区分主/子
		}
		if err := db.Create(&sub).Error; err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		created = append(created, gin.H{"node_id": sub.ID, "name": sub.Name, "type": sub.Protocol})
	}

	if len(created) > 0 {
		db.Model(mainNode).Update("deploy_mode", "multi")
	}

	if len(created) == 0 {
		utils.ErrorResponse(c, http.StatusBadRequest, "没有成功回传任何节点: "+errString(firstErr), firstErr)
		return
	}

	utils.CreateAuditLogSimple(c, "report_selfhost_nodes_batch", "custom_node", mainNode.ID,
		fmt.Sprintf("多协议节点回传成功: 共 %d 个", len(created)))

	utils.SuccessResponse(c, http.StatusOK, fmt.Sprintf("回传成功 %d 个节点", len(created)), gin.H{
		"created": created,
		"total":   len(created),
	})
}

// AgentHeartbeat 处理 agent 心跳（无鉴权，凭 install_id+token）。
// POST /api/v1/agent/heartbeat
func AgentHeartbeat(c *gin.Context) {
	var req struct {
		InstallID   string `json:"install_id"`
		Token       string `json:"token"`
		TrafficUp   int64  `json:"traffic_up"`   // 上行流量增量（字节），可选
		TrafficDown int64  `json:"traffic_down"` // 下行流量增量（字节），可选
		// Users 节点侧**按用户**上报（可选）。这是「用户此刻是否真的在连」的唯一秒级信号：
		// 第三方客户端不会给面板发心跳，只能靠节点侧从核心 API 采集（Xray statsquery /
		// sing-box clash_api /connections 的 metadata.user）后随心跳带上来。
		// 兼容性：数组缺省/为空时行为与旧版完全一致（自建节点目前是单凭据设计，
		// 装完只有一套 UUID，所有用户共用，因此暂时无法按用户区分，面板也不会报错）。
		Users []struct {
			UserID   uint   `json:"user_id,omitempty"` // 面板已知用户 ID 时可直接给
			Email    string `json:"email,omitempty"`   // 或用邮箱/用户名回查
			Username string `json:"username,omitempty"`
			UUID     string `json:"uuid,omitempty"` // 仅用于排障记录
			Conns    int    `json:"conns"`          // 当前活跃连接数（>0 即判为在线）
			Up       int64  `json:"up"`             // 累计/增量上行（字节）
			Down     int64  `json:"down"`           // 累计/增量下行（字节）
		} `json:"users"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "参数错误", err)
		return
	}
	if req.InstallID == "" || req.Token == "" {
		utils.ErrorResponse(c, http.StatusBadRequest, "install_id 和 token 不能为空", nil)
		return
	}

	db := database.GetDB()
	node, err := selfhost.GetByInstallID(db, req.InstallID)
	if err != nil {
		utils.ErrorResponse(c, http.StatusNotFound, "自建节点不存在", err)
		return
	}
	// 心跳不校验令牌过期（安装令牌过期只阻止安装回传，不应中断已上线节点的心跳）
	if err := selfhost.VerifyTokenAllowExpired(node, req.Token); err != nil {
		utils.ErrorResponse(c, http.StatusForbidden, "令牌无效或已过期", err)
		return
	}
	if err := selfhost.Heartbeat(db, node, req.TrafficUp, req.TrafficDown); err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "心跳更新失败: "+err.Error(), err)
		return
	}
	// 按用户上报（可选）：写入 Redis 在线集合 + 节流落库快照，用于后台显示「在线/活跃/静默」
	if len(req.Users) > 0 {
		activity.MarkNodeUsers(resolveHeartbeatUsers(db, req.Users))
	}
	utils.SuccessResponse(c, http.StatusOK, "ok", gin.H{"status": node.Status})
}

// resolveHeartbeatUsers 把节点上报的用户标识解析成面板用户 ID。
// 支持三种标识（任选其一）：user_id / email / username；
// 一次查询批量解析，避免 N 次往返；解析不到的条目直接丢弃（例如用户已被删除）。
func resolveHeartbeatUsers(db *gorm.DB, in []struct {
	UserID   uint   `json:"user_id,omitempty"`
	Email    string `json:"email,omitempty"`
	Username string `json:"username,omitempty"`
	UUID     string `json:"uuid,omitempty"`
	Conns    int    `json:"conns"`
	Up       int64  `json:"up"`
	Down     int64  `json:"down"`
}) []activity.NodeUserStat {
	ids := make([]uint, 0, len(in))
	emails := make([]string, 0, len(in))
	usernames := make([]string, 0, len(in))
	for _, u := range in {
		if u.UserID > 0 {
			ids = append(ids, u.UserID)
		}
		if u.Email != "" {
			emails = append(emails, u.Email)
		}
		if u.Username != "" {
			usernames = append(usernames, u.Username)
		}
	}
	resolved := make(map[string]uint)
	if len(ids) > 0 || len(emails) > 0 || len(usernames) > 0 {
		var users []models.User
		q := db.Model(&models.User{}).Select("id, username, email")
		switch {
		case len(ids) > 0 && len(emails) > 0:
			q = q.Where("id IN ? OR email IN ?", ids, emails)
		case len(ids) > 0:
			q = q.Where("id IN ?", ids)
		default:
			q = q.Where("email IN ?", emails)
		}
		if len(usernames) > 0 {
			q = q.Or("username IN ?", usernames)
		}
		if err := q.Find(&users).Error; err != nil {
			log.Printf("heartbeat: 解析用户失败: %v", err)
		}
		for _, u := range users {
			resolved[fmt.Sprintf("id:%d", u.ID)] = u.ID
			resolved["email:"+strings.ToLower(u.Email)] = u.ID
			resolved["name:"+u.Username] = u.ID
		}
	}

	out := make([]activity.NodeUserStat, 0, len(in))
	for _, u := range in {
		var uid uint
		if u.UserID > 0 {
			uid = resolved[fmt.Sprintf("id:%d", u.UserID)]
			if uid == 0 {
				// 节点直接给了 ID：即使本次查询没带出来也信任它（用户可能刚注册）
				uid = u.UserID
			}
		}
		if uid == 0 && u.Email != "" {
			uid = resolved["email:"+strings.ToLower(u.Email)]
		}
		if uid == 0 && u.Username != "" {
			uid = resolved["name:"+u.Username]
		}
		if uid == 0 {
			continue
		}
		out = append(out, activity.NodeUserStat{UserID: uid, Conns: u.Conns, Up: u.Up, Down: u.Down})
	}
	return out
}

// resolvePanelBaseURL 从请求推导面板基础地址（安装脚本回传用）。
// 优先级：X-Forwarded-Proto/Host 头 > 请求自身。
func resolvePanelBaseURL(c *gin.Context) string {
	scheme := "https"
	if proto := c.GetHeader("X-Forwarded-Proto"); proto != "" {
		if strings.Contains(proto, "http") {
			scheme = strings.Split(proto, ",")[0]
		}
	} else if c.Request.TLS == nil {
		scheme = "http"
	}
	host := c.GetHeader("X-Forwarded-Host")
	if host == "" {
		host = c.Request.Host
	}
	return scheme + "://" + host
}

// extractNodeLink 从节点 Config 反解出节点链接（前端展示用），解析失败返回空串。
func extractNodeLink(node models.CustomNode) string {
	if node.Config == "" {
		return ""
	}
	link, err := proxyNodeToLink(node.Config)
	if err != nil {
		return ""
	}
	return link
}

// proxyNodeToLink 尝试把存储的 ProxyNode JSON 还原为可分享链接。
func proxyNodeToLink(cfgJSON string) (string, error) {
	var p struct {
		Name     string `json:"Name"`
		Type     string `json:"Type"`
		Server   string `json:"Server"`
		Port     int    `json:"Port"`
		UUID     string `json:"UUID,omitempty"`
		Password string `json:"Password,omitempty"`
		Cipher   string `json:"Cipher,omitempty"`
		Network  string `json:"Network,omitempty"`
		TLS      bool   `json:"TLS,omitempty"`
	}
	if err := json.Unmarshal([]byte(cfgJSON), &p); err != nil {
		return "", err
	}
	switch p.Type {
	case "vless":
		q := url.Values{}
		q.Set("type", p.Network)
		if p.Network == "ws" {
			if opts, ok := extractOptions(cfgJSON); ok == nil {
				if path := opts["path"]; path != "" {
					q.Set("path", path)
				}
				if host := opts["host"]; host != "" {
					q.Set("host", host)
				}
			}
		}
		if p.TLS {
			q.Set("security", "tls")
		} else {
			q.Set("security", "none")
		}
		return "vless://" + p.UUID + "@" + p.Server + ":" + itoa(p.Port) + "?" + q.Encode() + "#" + p.Name, nil
	case "vmess":
		// vmess 链接为 base64 JSON，从 Options 还原
		m := map[string]any{
			"v": 2, "ps": p.Name, "add": p.Server, "port": p.Port,
			"id": p.UUID, "aid": 0, "net": p.Network, "type": "none",
		}
		if opts, ok := extractOptions(cfgJSON); ok == nil {
			if path := opts["path"]; path != "" {
				m["path"] = path
			}
			if host := opts["host"]; host != "" {
				m["host"] = host
			}
		}
		if p.TLS {
			m["tls"] = "tls"
		}
		b, _ := json.Marshal(m)
		return "vmess://" + base64.StdEncoding.EncodeToString(b), nil
	case "trojan":
		q := url.Values{}
		if p.Network == "ws" {
			q.Set("type", "ws")
			if opts, ok := extractOptions(cfgJSON); ok == nil {
				if path := opts["path"]; path != "" {
					q.Set("path", path)
				}
			}
		}
		if p.TLS {
			q.Set("security", "tls")
		}
		return "trojan://" + p.Password + "@" + p.Server + ":" + itoa(p.Port) + "?" + q.Encode() + "#" + p.Name, nil
	case "ss":
		userinfo := p.Cipher + ":" + p.Password
		return "ss://" + base64.StdEncoding.EncodeToString([]byte(userinfo)) + "@" + p.Server + ":" + itoa(p.Port) + "#" + p.Name, nil
	default:
		return "", errUnsupported
	}
}

var errUnsupported = errors.New("unsupported node type")

func itoa(i int) string {
	return strconv.Itoa(i)
}

// extractOptions 从 ProxyNode JSON 中取出 Options 内联字段。
func extractOptions(cfgJSON string) (map[string]string, error) {
	var raw map[string]any
	if err := json.Unmarshal([]byte(cfgJSON), &raw); err != nil {
		return nil, err
	}
	out := map[string]string{}
	if opts, ok := raw["Options"].(map[string]any); ok {
		for k, v := range opts {
			if s, ok := v.(string); ok {
				out[k] = s
			}
		}
	}
	return out, nil
}

// errString 将 error 安全转为字符串（nil → 空串）。
func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
