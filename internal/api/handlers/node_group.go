package handlers

import (
	"net/http"
	"strconv"
	"strings"

	"cboard-go/internal/core/database"
	"cboard-go/internal/models"
	"cboard-go/internal/utils"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// ListNodeGroups GET /api/v1/admin/node-groups
// 返回全部线路分组（专线/普通/VIP），附带每组下的节点数量（普通节点 + 专线节点）。
func ListNodeGroups(c *gin.Context) {
	db := database.GetDB()
	var groups []models.NodeGroup
	if err := db.Order("sort ASC, id ASC").Find(&groups).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "查询分组失败", err)
		return
	}

	type nodeCount struct {
		GroupID uint
		Cnt     int64
	}
	var normalCounts, customCounts []nodeCount
	db.Model(&models.Node{}).Select("group_id, COUNT(*) as cnt").Group("group_id").Scan(&normalCounts)
	db.Model(&models.CustomNode{}).Select("group_id, COUNT(*) as cnt").Group("group_id").Scan(&customCounts)
	normalMap := make(map[uint]int64, len(normalCounts))
	customMap := make(map[uint]int64, len(customCounts))
	for _, n := range normalCounts {
		normalMap[n.GroupID] = n.Cnt
	}
	for _, n := range customCounts {
		customMap[n.GroupID] = n.Cnt
	}

	items := make([]gin.H, 0, len(groups))
	for _, g := range groups {
		items = append(items, gin.H{
			"id":            g.ID,
			"name":          g.Name,
			"type":          g.Type,
			"sort":          g.Sort,
			"normal_count":  normalMap[g.ID],
			"special_count": customMap[g.ID],
			"total_count":   normalMap[g.ID] + customMap[g.ID],
			"created_at":    utils.FormatBeijingTime(g.CreatedAt),
		})
	}
	utils.SuccessResponse(c, http.StatusOK, "", gin.H{"items": items, "total": len(items)})
}

type nodeGroupRequest struct {
	Name string `json:"name" binding:"required"`
	Type string `json:"type"`
	Sort int    `json:"sort"`
}

func normalizeNodeGroupType(t string) string {
	switch strings.TrimSpace(strings.ToLower(t)) {
	case "special", "vip", "normal":
		return strings.TrimSpace(strings.ToLower(t))
	default:
		return "normal"
	}
}

// CreateNodeGroup POST /api/v1/admin/node-groups
func CreateNodeGroup(c *gin.Context) {
	var req nodeGroupRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "参数错误", err)
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		utils.ErrorResponse(c, http.StatusBadRequest, "分组名称不能为空", nil)
		return
	}
	db := database.GetDB()
	g := models.NodeGroup{Name: strings.TrimSpace(req.Name), Type: normalizeNodeGroupType(req.Type), Sort: req.Sort}
	if err := db.Create(&g).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "创建分组失败", err)
		return
	}
	utils.SuccessResponse(c, http.StatusOK, "分组创建成功", g)
}

// UpdateNodeGroup PUT /api/v1/admin/node-groups/:id
func UpdateNodeGroup(c *gin.Context) {
	id, _ := strconv.ParseUint(c.Param("id"), 10, 64)
	if id == 0 {
		utils.ErrorResponse(c, http.StatusBadRequest, "分组 ID 无效", nil)
		return
	}
	var req nodeGroupRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "参数错误", err)
		return
	}
	db := database.GetDB()
	var g models.NodeGroup
	if err := db.First(&g, id).Error; err != nil {
		utils.ErrorResponse(c, http.StatusNotFound, "分组不存在", nil)
		return
	}
	updates := map[string]interface{}{
		"name": strings.TrimSpace(req.Name),
		"type": normalizeNodeGroupType(req.Type),
		"sort": req.Sort,
	}
	if err := db.Model(&g).Updates(updates).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "更新分组失败", err)
		return
	}
	utils.SuccessResponse(c, http.StatusOK, "分组更新成功", g)
}

// DeleteNodeGroup DELETE /api/v1/admin/node-groups/:id
// 删除分组时，把该分组下的节点回退为未分组（group_id=0），不会删除节点本身。
func DeleteNodeGroup(c *gin.Context) {
	id, _ := strconv.ParseUint(c.Param("id"), 10, 64)
	if id == 0 {
		utils.ErrorResponse(c, http.StatusBadRequest, "分组 ID 无效", nil)
		return
	}
	db := database.GetDB()
	var g models.NodeGroup
	if err := db.First(&g, id).Error; err != nil {
		utils.ErrorResponse(c, http.StatusNotFound, "分组不存在", nil)
		return
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.Node{}).Where("group_id = ?", id).Update("group_id", 0).Error; err != nil {
			return err
		}
		if err := tx.Model(&models.CustomNode{}).Where("group_id = ?", id).Update("group_id", 0).Error; err != nil {
			return err
		}
		return tx.Delete(&models.NodeGroup{}, id).Error
	}); err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "删除分组失败", err)
		return
	}
	utils.SuccessResponse(c, http.StatusOK, "分组已删除，组内节点已回退为未分组", nil)
}

// BatchAssignNodeGroup POST /api/v1/admin/node-groups/batch-assign
// 批量把节点设置到某个线路分组（group_id=0 表示未分组）。
// 同时支持普通节点（node_ids）与专线节点（custom_node_ids）。
func BatchAssignNodeGroup(c *gin.Context) {
	var req struct {
		GroupID       uint   `json:"group_id"`
		NodeIDs       []uint `json:"node_ids"`
		CustomNodeIDs []uint `json:"custom_node_ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "参数错误", err)
		return
	}
	if len(req.NodeIDs) == 0 && len(req.CustomNodeIDs) == 0 {
		utils.ErrorResponse(c, http.StatusBadRequest, "请选择要分组的节点", nil)
		return
	}
	db := database.GetDB()
	// 校验分组存在（0 = 未分组，允许）
	if req.GroupID != 0 {
		var g models.NodeGroup
		if err := db.First(&g, req.GroupID).Error; err != nil {
			utils.ErrorResponse(c, http.StatusBadRequest, "目标分组不存在", nil)
			return
		}
	}
	affected := int64(0)
	if len(req.NodeIDs) > 0 {
		res := db.Model(&models.Node{}).Where("id IN ?", req.NodeIDs).Update("group_id", req.GroupID)
		if res.Error != nil {
			utils.ErrorResponse(c, http.StatusInternalServerError, "批量分组失败（普通节点）", res.Error)
			return
		}
		affected += res.RowsAffected
	}
	if len(req.CustomNodeIDs) > 0 {
		res := db.Model(&models.CustomNode{}).Where("id IN ?", req.CustomNodeIDs).Update("group_id", req.GroupID)
		if res.Error != nil {
			utils.ErrorResponse(c, http.StatusInternalServerError, "批量分组失败（专线节点）", res.Error)
			return
		}
		affected += res.RowsAffected
	}
	utils.SuccessResponse(c, http.StatusOK, "批量分组完成", gin.H{"updated": affected})
}
