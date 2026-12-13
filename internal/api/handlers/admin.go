package handlers

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"cboard-go/internal/core/database"
	"cboard-go/internal/middleware"
	"cboard-go/internal/models"
	"cboard-go/internal/services/cache_service"
	"cboard-go/internal/services/device"
	"cboard-go/internal/services/invite"
	"cboard-go/internal/utils"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func GetAdminInvites(c *gin.Context) {
	db := database.GetDB()
	query := db.Model(&models.InviteCode{})
	page, size, offset := getPagination(c)

	if userQuery := utils.SanitizeSearchKeyword(c.Query("user_query")); userQuery != "" {
		escapedQuery := utils.EscapeLikePattern(userQuery)
		query = query.Where("user_id IN (SELECT id FROM users WHERE username LIKE ? OR email LIKE ?)", "%"+escapedQuery+"%", "%"+escapedQuery+"%")
	}
	if code := utils.SanitizeSearchKeyword(c.Query("code")); code != "" {
		escapedCode := utils.EscapeLikePattern(code)
		query = query.Where("code LIKE ?", "%"+escapedCode+"%")
	}
	if isActiveStr := c.Query("is_active"); isActiveStr != "" {
		if isActiveStr == "true" || isActiveStr == "1" {
			query = query.Where("is_active = ?", true)
		} else if isActiveStr == "false" || isActiveStr == "0" {
			query = query.Where("is_active = ?", false)
		}
	}

	var total int64
	query.Count(&total)
	var inviteCodes []models.InviteCode
	if err := query.Preload("User").Offset(offset).Limit(size).Order("created_at DESC").Find(&inviteCodes).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "获取邀请码列表失败", err)
		return
	}

	var result []gin.H
	for _, code := range inviteCodes {
		var maxUses interface{}
		if code.MaxUses.Valid {
			maxUses = int(code.MaxUses.Int64)
		}
		var expiresAt interface{}
		if code.ExpiresAt.Valid {
			expiresAt = utils.FormatBeijingTime(code.ExpiresAt.Time)
		}

		username, email := "", ""
		if code.User.ID != 0 {
			username, email = code.User.Username, code.User.Email
		}

		result = append(result, gin.H{
			"id":             code.ID,
			"code":           code.Code,
			"user_id":        code.UserID,
			"username":       username,
			"user_email":     email,
			"email":          email,
			"used_count":     code.UsedCount,
			"max_uses":       maxUses,
			"expires_at":     expiresAt,
			"reward_type":    code.RewardType,
			"inviter_reward": code.InviterReward,
			"invitee_reward": code.InviteeReward,
			"is_active":      code.IsActive,
			"created_at":     utils.FormatBeijingTime(code.CreatedAt),
		})
	}
	utils.SuccessResponse(c, http.StatusOK, "", utils.PaginatedList(result, "invite_codes", total, page, size))
}

func GetAdminInviteRelations(c *gin.Context) {
	db := database.GetDB()
	query := db.Model(&models.InviteRelation{})
	page, size, offset := getPagination(c)

	if inviterQuery := utils.SanitizeSearchKeyword(c.Query("inviter_query")); inviterQuery != "" {
		escapedQuery := utils.EscapeLikePattern(inviterQuery)
		query = query.Where("inviter_id IN (SELECT id FROM users WHERE username LIKE ? OR email LIKE ?)", "%"+escapedQuery+"%", "%"+escapedQuery+"%")
	}
	if inviteeQuery := utils.SanitizeSearchKeyword(c.Query("invitee_query")); inviteeQuery != "" {
		escapedQuery := utils.EscapeLikePattern(inviteeQuery)
		query = query.Where("invitee_id IN (SELECT id FROM users WHERE username LIKE ? OR email LIKE ?)", "%"+escapedQuery+"%", "%"+escapedQuery+"%")
	}

	var total int64
	query.Count(&total)
	var relations []models.InviteRelation
	if err := query.Preload("Inviter").Preload("Invitee").Preload("InviteCode").Offset(offset).Limit(size).Order("created_at DESC").Find(&relations).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "获取邀请关系列表失败", err)
		return
	}

	var result []gin.H
	for _, relation := range relations {
		inviteCode := ""
		if relation.InviteCode.ID != 0 && relation.InviteCode.Code != "" {
			inviteCode = relation.InviteCode.Code
		}

		inviterUsername, inviterEmail := "", ""
		if relation.Inviter.ID != 0 {
			inviterUsername, inviterEmail = relation.Inviter.Username, relation.Inviter.Email
		}

		inviteeUsername, inviteeEmail := "", ""
		if relation.Invitee.ID != 0 {
			inviteeUsername, inviteeEmail = relation.Invitee.Username, relation.Invitee.Email
		}

		result = append(result, gin.H{
			"id":                        relation.ID,
			"invite_code":               inviteCode,
			"inviter_id":                relation.InviterID,
			"inviter_username":          inviterUsername,
			"inviter_email":             inviterEmail,
			"invitee_id":                relation.InviteeID,
			"invitee_username":          inviteeUsername,
			"invitee_email":             inviteeEmail,
			"inviter_reward_amount":     relation.InviterRewardAmount,
			"inviter_reward_given":      relation.InviterRewardGiven,
			"invitee_reward_amount":     relation.InviteeRewardAmount,
			"invitee_reward_given":      relation.InviteeRewardGiven,
			"invitee_total_consumption": relation.InviteeTotalConsumption,
			"created_at":                utils.FormatBeijingTime(relation.CreatedAt),
		})
	}
	utils.SuccessResponse(c, http.StatusOK, "", utils.PaginatedList(result, "relations", total, page, size))
}

// GetAdminInviteStatistics 邀请统计（后台「邀请管理」顶部卡片）。
//
// 字段命名与语义在这里统一定义，前端直接使用，避免再出现「前后端字段名不一致 →
// 页面永远显示 0」的问题（历史上 total_codes/total_relations/total_reward 都与后端
// 返回名对不上，total_consumption 后端根本没返回，导致统计一直不准）。
//
// 同时保留旧的 *_invite_* 字段名以兼容仍在调用旧名字的客户端。
func GetAdminInviteStatistics(c *gin.Context) {
	db := database.GetDB()
	var stats struct {
		TotalInviteCodes     int64   `json:"total_invite_codes"`
		ActiveInviteCodes    int64   `json:"active_invite_codes"`
		TotalInviteRelations int64   `json:"total_invite_relations"`
		TotalInviteReward    float64 `json:"total_invite_reward"`

		// 前端「邀请管理」直接使用的字段（语义明确）
		TotalCodes        int64   `json:"total_codes"`
		ActiveCodes       int64   `json:"active_codes"`
		TotalRelations    int64   `json:"total_relations"`
		TotalInviters     int64   `json:"total_inviters"`
		PurchasedCount    int64   `json:"purchased_count"`
		TotalConsumption  float64 `json:"total_consumption"`
		RewardGivenAmount float64 `json:"reward_given_amount"`
		RewardPending     float64 `json:"reward_pending_amount"`
		RewardTotalAmount float64 `json:"reward_total_amount"`
	}
	if err := db.Raw(`
		SELECT
			(SELECT COUNT(*) FROM invite_codes) AS total_invite_codes,
			(SELECT COUNT(*) FROM invite_codes WHERE is_active = ?) AS active_invite_codes,
			(SELECT COUNT(*) FROM invite_relations) AS total_invite_relations,
			(SELECT COALESCE(SUM(CASE WHEN inviter_reward_given THEN inviter_reward_amount ELSE 0 END), 0) FROM invite_relations) AS total_invite_reward,
			(SELECT COUNT(*) FROM invite_codes) AS total_codes,
			(SELECT COUNT(*) FROM invite_codes WHERE is_active = ?) AS active_codes,
			(SELECT COUNT(*) FROM invite_relations) AS total_relations,
			(SELECT COUNT(DISTINCT inviter_id) FROM invite_relations) AS total_inviters,
			(SELECT COUNT(*) FROM invite_relations WHERE invitee_first_order_id IS NOT NULL OR invitee_total_consumption > 0) AS purchased_count,
			(SELECT COALESCE(SUM(invitee_total_consumption), 0) FROM invite_relations) AS total_consumption,
			(SELECT COALESCE(SUM(CASE WHEN inviter_reward_given THEN inviter_reward_amount ELSE 0 END), 0) FROM invite_relations) AS reward_given_amount,
			(SELECT COALESCE(SUM(CASE WHEN inviter_reward_given = 0 THEN inviter_reward_amount ELSE 0 END), 0) FROM invite_relations) AS reward_pending_amount,
			(SELECT COALESCE(SUM(inviter_reward_amount), 0) FROM invite_relations) AS reward_total_amount
	`, true, true).Scan(&stats).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "获取邀请统计失败", err)
		return
	}
	utils.SuccessResponse(c, http.StatusOK, "", stats)
}

// GetAdminInviteInviters 邀请人维度列表（后台「邀请管理」的主表）。
//
// 一行 = 一个邀请人，聚合其邀请码数量与邀请结果，避免把「邀请码列表 / 邀请关系 /
// 邀请统计」拆成三个页签来回对照。点击某行由 GetAdminInviterDetail 展开明细。
func GetAdminInviteInviters(c *gin.Context) {
	db := database.GetDB()
	p := utils.ParsePaginationWithDefaultSize(c, 20)
	keyword := strings.TrimSpace(c.Query("keyword"))
	if keyword == "" {
		keyword = strings.TrimSpace(c.Query("search"))
	}

	base := `
		FROM invite_relations r
		LEFT JOIN users u ON u.id = r.inviter_id
	`
	where := ""
	args := []interface{}{}
	if keyword != "" {
		kw := "%" + utils.EscapeLikePattern(utils.SanitizeSearchKeyword(keyword)) + "%"
		where = " WHERE u.username LIKE ? OR u.email LIKE ? OR r.inviter_id = ?"
		args = append(args, kw, kw, parseUintOrZero(keyword))
	}

	var total int64
	if err := db.Raw("SELECT COUNT(DISTINCT r.inviter_id) "+base+where, args...).Scan(&total).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "统计邀请人数量失败", err)
		return
	}

	type row struct {
		InviterID      uint    `json:"inviter_id"`
		Username       string  `json:"username"`
		Email          string  `json:"email"`
		InvitedCount   int64   `json:"invited_count"`
		PurchasedCount int64   `json:"purchased_count"`
		Consumption    float64 `json:"consumption"`
		RewardGiven    float64 `json:"reward_given"`
		RewardPending  float64 `json:"reward_pending"`
		CodeCount      int64   `json:"code_count"`
		LastInvitedAt  string  `json:"last_invited_at"`
	}
	var rows []row
	query := `
		SELECT r.inviter_id AS inviter_id,
		       COALESCE(u.username, '') AS username,
		       COALESCE(u.email, '') AS email,
		       COUNT(*) AS invited_count,
		       SUM(CASE WHEN r.invitee_first_order_id IS NOT NULL OR r.invitee_total_consumption > 0 THEN 1 ELSE 0 END) AS purchased_count,
		       COALESCE(SUM(r.invitee_total_consumption), 0) AS consumption,
		       COALESCE(SUM(CASE WHEN r.inviter_reward_given THEN r.inviter_reward_amount ELSE 0 END), 0) AS reward_given,
		       COALESCE(SUM(CASE WHEN r.inviter_reward_given = 0 THEN r.inviter_reward_amount ELSE 0 END), 0) AS reward_pending,
		       (SELECT COUNT(*) FROM invite_codes c WHERE c.user_id = r.inviter_id) AS code_count,
		       COALESCE(MAX(r.created_at), '') AS last_invited_at
	` + base + where + `
		GROUP BY r.inviter_id
		ORDER BY invited_count DESC, r.inviter_id ASC
		LIMIT ? OFFSET ?
	`
	queryArgs := append(append([]interface{}{}, args...), p.Size, p.GetOffset())
	if err := db.Raw(query, queryArgs...).Scan(&rows).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "获取邀请人列表失败", err)
		return
	}
	if rows == nil {
		rows = []row{}
	}
	utils.SuccessResponse(c, http.StatusOK, "", gin.H{
		"list":  rows,
		"items": rows,
		"total": total,
		"page":  p.Page,
		"size":  p.Size,
	})
}

// GetAdminInviterDetail 单个邀请人的明细：邀请码 + 邀请关系（供列表点开抽屉展示）。
func GetAdminInviterDetail(c *gin.Context) {
	inviterID := parseUintOrZero(c.Param("id"))
	if inviterID == 0 {
		utils.ErrorResponse(c, http.StatusBadRequest, "无效的邀请人 ID", nil)
		return
	}
	db := database.GetDB()

	var user models.User
	if err := db.First(&user, inviterID).Error; err != nil {
		utils.ErrorResponse(c, http.StatusNotFound, "邀请人不存在", err)
		return
	}

	var codes []models.InviteCode
	if err := db.Where("user_id = ?", inviterID).Order("id DESC").Find(&codes).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "获取邀请码失败", err)
		return
	}
	codeViews := make([]gin.H, 0, len(codes))
	for _, code := range codes {
		item := gin.H{
			"id":             code.ID,
			"code":           code.Code,
			"used_count":     code.UsedCount,
			"is_active":      code.IsActive,
			"inviter_reward": code.InviterReward,
			"invitee_reward": code.InviteeReward,
			"created_at":     utils.FormatBeijingTime(code.CreatedAt),
		}
		if code.MaxUses.Valid {
			item["max_uses"] = code.MaxUses.Int64
		}
		if code.ExpiresAt.Valid {
			item["expires_at"] = utils.FormatBeijingTime(code.ExpiresAt.Time)
		}
		codeViews = append(codeViews, item)
	}

	records, summary, err := invite.ListRecords(db, inviterID)
	if err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "获取邀请关系失败", err)
		return
	}
	if records == nil {
		records = []invite.Record{}
	}

	utils.SuccessResponse(c, http.StatusOK, "", gin.H{
		"user": gin.H{
			"id":                  user.ID,
			"username":            user.Username,
			"email":               user.Email,
			"balance":             user.Balance,
			"total_invite_count":  user.TotalInviteCount,
			"total_invite_reward": user.TotalInviteReward,
			"created_at":          utils.FormatBeijingTime(user.CreatedAt),
		},
		"codes":     codeViews,
		"relations": records,
		"summary":   summary,
	})
}

func BatchDeleteInviteCodes(c *gin.Context) {
	ids, err := parseBatchUintIDs(c, "ids", "code_ids", "invite_code_ids")
	if err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "请求参数错误: 需提供邀请码ID数组", err)
		return
	}

	db := database.GetDB()
	var deletedCount int64
	var disabledCount int64

	if err := db.Transaction(func(tx *gorm.DB) error {
		var inviteCodes []models.InviteCode
		if err := tx.Where("id IN ?", ids).Find(&inviteCodes).Error; err != nil {
			return err
		}
		if len(inviteCodes) == 0 {
			return gorm.ErrRecordNotFound
		}

		for _, code := range inviteCodes {
			if code.UsedCount > 0 {
				if code.IsActive {
					if err := tx.Model(&models.InviteCode{}).
						Where("id = ?", code.ID).
						Update("is_active", false).Error; err != nil {
						return err
					}
					disabledCount++
				}
				continue
			}

			if err := tx.Where("invite_code_id = ?", code.ID).
				Delete(&models.InviteRelation{}).Error; err != nil {
				return err
			}
			if err := tx.Delete(&code).Error; err != nil {
				return err
			}
			deletedCount++
		}
		return nil
	}); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			utils.ErrorResponse(c, http.StatusNotFound, "未找到可操作的邀请码", err)
			return
		}
		utils.ErrorResponse(c, http.StatusInternalServerError, "批量删除邀请码失败", err)
		return
	}

	utils.CreateAuditLogSimple(c, "batch_delete_invite_codes", "invite_code", 0,
		fmt.Sprintf("管理员批量删除邀请码: request_count=%d, deleted=%d, disabled=%d", len(ids), deletedCount, disabledCount))
	utils.SuccessResponse(c, http.StatusOK, "批量处理成功", gin.H{
		"requested_count": len(ids),
		"deleted_count":   deletedCount,
		"disabled_count":  disabledCount,
	})
}

func BatchDeleteInviteRelations(c *gin.Context) {
	ids, err := parseBatchUintIDs(c, "ids", "relation_ids", "invite_relation_ids")
	if err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "请求参数错误: 需提供邀请关系ID数组", err)
		return
	}

	db := database.GetDB()
	result := db.Where("id IN ?", ids).Delete(&models.InviteRelation{})
	if result.Error != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "批量删除邀请关系失败", result.Error)
		return
	}
	if result.RowsAffected == 0 {
		utils.ErrorResponse(c, http.StatusNotFound, "未找到可删除的邀请关系", nil)
		return
	}

	utils.CreateAuditLogSimple(c, "batch_delete_invite_relations", "invite_relation", 0,
		fmt.Sprintf("管理员批量删除邀请关系: request_count=%d, deleted=%d", len(ids), result.RowsAffected))
	utils.SuccessResponse(c, http.StatusOK, "批量删除成功", gin.H{
		"requested_count": len(ids),
		"deleted_count":   result.RowsAffected,
	})
}

func GetAdminTickets(c *gin.Context) {
	db := database.GetDB()
	query := db.Model(&models.Ticket{}).Preload("User")
	page, size, offset := getPagination(c)

	if keyword := utils.SanitizeSearchKeyword(c.Query("keyword")); keyword != "" {
		escapedKeyword := utils.EscapeLikePattern(keyword)
		query = query.Where("ticket_no LIKE ? OR title LIKE ? OR content LIKE ?", "%"+escapedKeyword+"%", "%"+escapedKeyword+"%", "%"+escapedKeyword+"%")
	}
	if status := c.Query("status"); status != "" {
		query = query.Where("status = ?", status)
	}
	if ticketType := c.Query("type"); ticketType != "" {
		query = query.Where("type = ?", ticketType)
	}
	if priority := c.Query("priority"); priority != "" {
		query = query.Where("priority = ?", priority)
	}

	var total int64
	query.Count(&total)
	var tickets []models.Ticket
	if err := query.Offset(offset).Limit(size).Order("created_at DESC").Find(&tickets).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "获取工单列表失败", err)
		return
	}

	adminUser, _ := middleware.GetCurrentUser(c)
	adminUserID := uint(0)
	if adminUser != nil {
		adminUserID = adminUser.ID
	}

	ticketList := make([]gin.H, 0)

	if len(tickets) > 0 {
		// 批量查询回复数，避免 N+1
		ticketIDs := make([]uint, len(tickets))
		for i, t := range tickets {
			ticketIDs[i] = t.ID
		}

		// 批量获取 repliesCount
		type CountResult struct {
			TicketID uint
			Cnt      int64
		}
		var repliesCounts []CountResult
		db.Model(&models.TicketReply{}).Select("ticket_id, COUNT(*) as cnt").
			Where("ticket_id IN ?", ticketIDs).Group("ticket_id").Find(&repliesCounts)
		repliesMap := make(map[uint]int64)
		for _, r := range repliesCounts {
			repliesMap[r.TicketID] = r.Cnt
		}

		// 批量获取 unreadRepliesCount
		unreadMap := make(map[uint]int64)
		if adminUserID > 0 {
			var unreadCounts []CountResult
			db.Model(&models.TicketReply{}).Select("ticket_id, COUNT(*) as cnt").
				Joins(ticketReadJoin(adminUserID)).
				Where("ticket_replies.ticket_id IN ? AND ticket_replies.is_admin = ? AND (ticket_read_state.read_at IS NULL OR ticket_replies.created_at > ticket_read_state.read_at)",
					ticketIDs, false).
				Group("ticket_id").Find(&unreadCounts)
			for _, r := range unreadCounts {
				unreadMap[r.TicketID] = r.Cnt
			}
		}

		readMap := getTicketReadAtMap(db, ticketIDs, adminUserID)

		for _, ticket := range tickets {
			repliesCount := repliesMap[ticket.ID]
			unreadRepliesCount := unreadMap[ticket.ID]
			_, hasRead := readMap[ticket.ID]
			hasNewTicket := !hasRead
			hasUnread := unreadRepliesCount > 0 || hasNewTicket

			ticketList = append(ticketList, gin.H{
				"id":             ticket.ID,
				"ticket_no":      ticket.TicketNo,
				"user_id":        ticket.UserID,
				"user":           ticket.User,
				"title":          ticket.Title,
				"content":        ticket.Content,
				"type":           ticket.Type,
				"status":         ticket.Status,
				"priority":       ticket.Priority,
				"admin_notes":    ticket.AdminNotes,
				"replies_count":  repliesCount,
				"unread_replies": unreadRepliesCount,
				"has_unread":     hasUnread,
				"has_new_ticket": hasNewTicket,
				"created_at":     utils.FormatBeijingTime(ticket.CreatedAt),
				"updated_at":     utils.FormatBeijingTime(ticket.UpdatedAt),
			})
		}
	}
	utils.SuccessResponse(c, http.StatusOK, "", utils.PaginatedList(ticketList, "tickets", total, page, size))
}

func GetAdminTicketStatistics(c *gin.Context) {
	db := database.GetDB()
	var stats struct {
		Total      int64 `json:"total"`
		Pending    int64 `json:"pending"`
		Processing int64 `json:"processing"`
		Resolved   int64 `json:"resolved"`
		Closed     int64 `json:"closed"`
	}
	db.Raw(`
		SELECT
			COUNT(*) AS total,
			COALESCE(SUM(CASE WHEN status = ? THEN 1 ELSE 0 END), 0) AS pending,
			COALESCE(SUM(CASE WHEN status = ? THEN 1 ELSE 0 END), 0) AS processing,
			COALESCE(SUM(CASE WHEN status = ? THEN 1 ELSE 0 END), 0) AS resolved,
			COALESCE(SUM(CASE WHEN status = ? THEN 1 ELSE 0 END), 0) AS closed
		FROM tickets
	`, "pending", "processing", "resolved", "closed").Scan(&stats)
	utils.SuccessResponse(c, http.StatusOK, "", stats)
}

func GetAdminTicket(c *gin.Context) {
	id := c.Param("id")
	db := database.GetDB()
	var ticket models.Ticket
	if err := db.Preload("User").
		Preload("Replies", func(db *gorm.DB) *gorm.DB { return db.Order("created_at ASC") }).
		Preload("Attachments").First(&ticket, id).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			utils.ErrorResponse(c, http.StatusNotFound, "工单不存在", err)
		} else {
			utils.ErrorResponse(c, http.StatusInternalServerError, "获取工单失败", err)
		}
		return
	}

	var repliesCount int64
	db.Model(&models.TicketReply{}).Where("ticket_id = ?", ticket.ID).Count(&repliesCount)
	adminUser, _ := middleware.GetCurrentUser(c)
	adminUserID := uint(0)
	if adminUser != nil {
		adminUserID = adminUser.ID
	}

	if adminUserID > 0 {
		processTicketReadStatus(db, &ticket, adminUserID, true)
	}

	replies := make([]gin.H, 0)
	for _, reply := range ticket.Replies {
		replyData := gin.H{
			"id":         reply.ID,
			"ticket_id":  reply.TicketID,
			"user_id":    reply.UserID,
			"content":    reply.Content,
			"is_admin":   reply.IsAdmin,
			"created_at": utils.FormatBeijingTime(reply.CreatedAt),
		}
		if !reply.IsAdmin {
			replyData["is_unread"] = false
			replyData["is_user_reply"] = true
		} else {
			replyData["is_admin_reply"] = true
		}
		replies = append(replies, replyData)
	}

	attachments := make([]gin.H, 0)
	for _, attachment := range ticket.Attachments {
		att := gin.H{
			"id":          attachment.ID,
			"ticket_id":   attachment.TicketID,
			"file_name":   attachment.FileName,
			"file_path":   attachment.FilePath,
			"uploaded_by": attachment.UploadedBy,
			"created_at":  utils.FormatBeijingTime(attachment.CreatedAt),
		}
		if attachment.ReplyID != nil {
			att["reply_id"] = *attachment.ReplyID
		}
		if attachment.FileSize != nil {
			att["file_size"] = *attachment.FileSize
		}
		if attachment.FileType != nil {
			att["file_type"] = *attachment.FileType
		}
		attachments = append(attachments, att)
	}

	ticketData := gin.H{
		"id":            ticket.ID,
		"ticket_no":     ticket.TicketNo,
		"user_id":       ticket.UserID,
		"user":          ticket.User,
		"title":         ticket.Title,
		"content":       ticket.Content,
		"type":          ticket.Type,
		"status":        ticket.Status,
		"priority":      ticket.Priority,
		"admin_notes":   ticket.AdminNotes,
		"replies":       replies,
		"replies_count": repliesCount,
		"attachments":   attachments,
		"created_at":    utils.FormatBeijingTime(ticket.CreatedAt),
		"updated_at":    utils.FormatBeijingTime(ticket.UpdatedAt),
	}
	if ticket.Rating != nil {
		ticketData["rating"] = *ticket.Rating
	}
	if ticket.RatingComment != nil {
		ticketData["rating_comment"] = *ticket.RatingComment
	}
	if ticket.ResolvedAt != nil {
		ticketData["resolved_at"] = utils.FormatBeijingTime(*ticket.ResolvedAt)
	}
	if ticket.ClosedAt != nil {
		ticketData["closed_at"] = utils.FormatBeijingTime(*ticket.ClosedAt)
	}

	utils.SuccessResponse(c, http.StatusOK, "", gin.H{"ticket": ticketData})
}

func GetAdminCoupons(c *gin.Context) {
	db := database.GetDB()
	query := db.Model(&models.Coupon{})
	page, size, offset := getPagination(c)

	if keyword := utils.SanitizeSearchKeyword(c.Query("keyword")); keyword != "" {
		escapedKeyword := utils.EscapeLikePattern(keyword)
		query = query.Where("code LIKE ? OR name LIKE ?", "%"+escapedKeyword+"%", "%"+escapedKeyword+"%")
	}
	if status := c.Query("status"); status != "" {
		switch status {
		case "active":
			query = query.Where("status = ?", "active")
		case "inactive":
			query = query.Where("status = ?", "inactive")
		case "expired":
			query = query.Where("valid_until < ?", utils.GetBeijingTime())
		}
	}
	if couponType := c.Query("type"); couponType != "" {
		query = query.Where("type = ?", couponType)
	}

	var total int64
	query.Count(&total)
	var coupons []models.Coupon
	if err := query.Offset(offset).Limit(size).Order("created_at DESC").Find(&coupons).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "获取优惠券列表失败", err)
		return
	}
	utils.SuccessResponse(c, http.StatusOK, "", utils.PaginatedList(coupons, "coupons", total, page, size))
}

func GetAdminUserLevels(c *gin.Context) {
	query := database.GetDB().Order("level_order ASC")
	// active_only=true：只回启用中的等级（后台「添加用户 → 用户等级」下拉用）
	if strings.EqualFold(strings.TrimSpace(c.Query("active_only")), "true") {
		query = query.Where("is_active = ?", true)
	}
	var userLevels []models.UserLevel
	if err := query.Find(&userLevels).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "获取用户等级列表失败", err)
		return
	}
	utils.SuccessResponse(c, http.StatusOK, "", userLevels)
}

func CreateUserLevel(c *gin.Context) {
	var req struct {
		LevelName      string  `json:"level_name" binding:"required"`
		LevelOrder     int     `json:"level_order" binding:"required"`
		MinConsumption float64 `json:"min_consumption"`
		DiscountRate   float64 `json:"discount_rate"`
		Color          string  `json:"color"`
		IconURL        string  `json:"icon_url"`
		Benefits       string  `json:"benefits"`
		IsActive       bool    `json:"is_active"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "请求参数错误", err)
		return
	}

	db := database.GetDB()
	var existing models.UserLevel
	if err := db.Where("level_name = ?", req.LevelName).First(&existing).Error; err == nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "等级名称已存在", nil)
		return
	}
	if err := db.Where("level_order = ?", req.LevelOrder).First(&existing).Error; err == nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "等级顺序已存在", nil)
		return
	}

	userLevel := models.UserLevel{
		LevelName:      req.LevelName,
		LevelOrder:     req.LevelOrder,
		MinConsumption: req.MinConsumption,
		DiscountRate:   req.DiscountRate,
		Color:          req.Color,
		IsActive:       req.IsActive,
	}
	if req.IconURL != "" {
		userLevel.IconURL = database.NullString(req.IconURL)
	}
	if req.Benefits != "" {
		userLevel.Benefits = database.NullString(req.Benefits)
	}

	if err := db.Create(&userLevel).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "创建用户等级失败", err)
		return
	}
	utils.CreateAuditLogSimple(c, "create_user_level", "user_level", userLevel.ID, fmt.Sprintf("管理员操作: 创建用户等级 %s", userLevel.LevelName))
	utils.SuccessResponse(c, http.StatusCreated, "", userLevel)
}

func UpdateUserLevel(c *gin.Context) {
	id := c.Param("id")
	db := database.GetDB()
	var userLevel models.UserLevel
	if err := db.First(&userLevel, id).Error; err != nil {
		utils.ErrorResponse(c, http.StatusNotFound, "用户等级不存在", err)
		return
	}

	var req struct {
		LevelName      string  `json:"level_name"`
		LevelOrder     int     `json:"level_order"`
		MinConsumption float64 `json:"min_consumption"`
		DiscountRate   float64 `json:"discount_rate"`
		Color          string  `json:"color"`
		IconURL        *string `json:"icon_url"`
		Benefits       *string `json:"benefits"`
		IsActive       *bool   `json:"is_active"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "请求参数错误", err)
		return
	}

	if req.LevelName != "" && req.LevelName != userLevel.LevelName {
		var existing models.UserLevel
		if err := db.Where("level_name = ? AND id != ?", req.LevelName, id).First(&existing).Error; err == nil {
			utils.ErrorResponse(c, http.StatusBadRequest, "等级名称已存在", nil)
			return
		}
		userLevel.LevelName = req.LevelName
	}
	if req.LevelOrder > 0 && req.LevelOrder != userLevel.LevelOrder {
		var existing models.UserLevel
		if err := db.Where("level_order = ? AND id != ?", req.LevelOrder, id).First(&existing).Error; err == nil {
			utils.ErrorResponse(c, http.StatusBadRequest, "等级顺序已存在", nil)
			return
		}
		userLevel.LevelOrder = req.LevelOrder
	}
	if req.MinConsumption >= 0 {
		userLevel.MinConsumption = req.MinConsumption
	}
	if req.DiscountRate > 0 {
		userLevel.DiscountRate = req.DiscountRate
	}
	if req.Color != "" {
		userLevel.Color = req.Color
	}
	if req.IconURL != nil {
		userLevel.IconURL = database.NullString(*req.IconURL)
	}
	if req.Benefits != nil {
		userLevel.Benefits = database.NullString(*req.Benefits)
	}
	if req.IsActive != nil {
		userLevel.IsActive = *req.IsActive
	}

	if err := db.Save(&userLevel).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "更新用户等级失败", err)
		return
	}
	utils.CreateAuditLogSimple(c, "update_user_level", "user_level", userLevel.ID, fmt.Sprintf("管理员操作: 更新用户等级 %s", userLevel.LevelName))
	utils.SuccessResponse(c, http.StatusOK, "更新成功", userLevel)
}

func DeleteUserLevel(c *gin.Context) {
	id := c.Param("id")
	db := database.GetDB()

	var userLevel models.UserLevel
	if err := db.First(&userLevel, id).Error; err != nil {
		utils.ErrorResponse(c, http.StatusNotFound, "用户等级不存在", err)
		return
	}

	var affectedUsers int64
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.User{}).
			Where("user_level_id = ?", userLevel.ID).
			Count(&affectedUsers).Error; err != nil {
			return err
		}

		if affectedUsers > 0 {
			if err := tx.Model(&models.User{}).
				Where("user_level_id = ?", userLevel.ID).
				Updates(map[string]interface{}{
					"user_level_id":    gorm.Expr("NULL"),
					"level_expires_at": gorm.Expr("NULL"),
				}).Error; err != nil {
				return err
			}
		}

		return tx.Delete(&userLevel).Error
	}); err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "删除用户等级失败", err)
		return
	}

	utils.CreateAuditLogSimple(c, "delete_user_level", "user_level", userLevel.ID,
		fmt.Sprintf("管理员操作: 删除用户等级 %s, 受影响用户数=%d", userLevel.LevelName, affectedUsers))
	utils.SuccessResponse(c, http.StatusOK, "删除成功", gin.H{
		"affected_users": affectedUsers,
	})
}

func GetUserLevel(c *gin.Context) {
	user, ok := middleware.GetCurrentUser(c)
	if !ok {
		utils.ErrorResponse(c, http.StatusUnauthorized, "未登录", nil)
		return
	}
	var userLevel models.UserLevel
	if user.UserLevelID.Valid {
		database.GetDB().First(&userLevel, user.UserLevelID.Int64)
	}
	utils.SuccessResponse(c, http.StatusOK, "", userLevel)
}

func GetUserSubscription(c *gin.Context) {
	user, ok := middleware.GetCurrentUser(c)
	if !ok {
		utils.ErrorResponse(c, http.StatusUnauthorized, "未登录", nil)
		return
	}
	db := database.GetDB()
	var subscription models.Subscription
	if err := db.Where("user_id = ?", user.ID).First(&subscription).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			utils.SuccessResponse(c, http.StatusOK, "", nil)
			return
		}
		utils.ErrorResponse(c, http.StatusInternalServerError, "获取订阅失败", err)
		return
	}

	// 订阅链接用「订阅域名」（subscription_domain）：官网域名被墙的地区客户也能订阅；
	// 老域名继续可用（同一后端、token 通用），所以这里换域名不会让已发出的地址失效。
	baseURL := utils.SubscriptionBaseURL(c.Request, database.GetDB())
	clashURL := fmt.Sprintf("%s/api/v1/client/subscribe?token=%s&type=clash", baseURL, subscription.SubscriptionURL)
	universalURL := fmt.Sprintf("%s/api/v1/client/subscribe?token=%s", baseURL, subscription.SubscriptionURL)
	multiURLs := getMultiClientSubscriptionURLs(c, subscription.SubscriptionURL)
	expiryDate := "未设置"
	if !subscription.ExpireTime.IsZero() {
		expiryDate = utils.FormatBeijingTime(subscription.ExpireTime)
	}
	encodedURL := base64.StdEncoding.EncodeToString([]byte(universalURL))
	expiryDisplay := expiryDate
	if expiryDisplay == "未设置" {
		expiryDisplay = subscription.SubscriptionURL
	}
	qrcodeURL := fmt.Sprintf("sub://%s#%s", encodedURL, url.QueryEscape(expiryDisplay))

	remainingDays := 0
	isExpired := false
	if !subscription.ExpireTime.IsZero() {
		remainingDays, isExpired = utils.RemainingDays(utils.ToBeijingTime(subscription.ExpireTime), utils.GetBeijingTime())
	}
	onlineDevices, _ := device.CountRecentDevices(db, subscription.ID, device.DisplayWindow)
	var specialNodeCount int64
	db.Model(&models.UserCustomNode{}).Where("user_id = ?", user.ID).Count(&specialNodeCount)

	utils.SuccessResponse(c, http.StatusOK, "", gin.H{
		"id":               subscription.ID,
		"subscription_url": subscription.SubscriptionURL,
		"clash_url":        clashURL,
		"universal_url":    universalURL,
		"stash_url":        multiURLs["stash_url"],
		"surge_url":        multiURLs["surge_url"],
		"quantumultx_url":  multiURLs["quantumultx_url"],
		"loon_url":         multiURLs["loon_url"],
		"singbox_url":      multiURLs["singbox_url"],
		"shadowrocket_url": multiURLs["shadowrocket_url"],
		// 备用订阅地址（主域名之外的其它域名，同一 token、同一份配置）：
		// 某个域名在用户所在地区被墙时，前端展示给用户、客户端也可逐个尝试。
		"subscribe_urls":                 multiURLs["subscribe_urls"],
		"universal_urls":                 multiURLs["universal_urls"],
		"qrcode_url":                     qrcodeURL,
		"device_limit":                   subscription.DeviceLimit,
		"current_devices":                onlineDevices,
		"status":                         subscription.Status,
		"is_active":                      subscription.IsActive,
		"expire_time":                    expiryDate,
		"expiryDate":                     expiryDate,
		"remaining_days":                 remainingDays,
		"is_expired":                     isExpired,
		"created_at":                     utils.FormatBeijingTime(subscription.CreatedAt),
		"has_special_nodes":              specialNodeCount > 0,
		"special_node_count":             specialNodeCount,
		"special_node_subscription_type": user.SpecialNodeSubscriptionType,
		"special_node_unlimited_devices": user.SpecialNodeUnlimitedDevices,
	})
}

func GetUserTheme(c *gin.Context) {
	user, ok := middleware.GetCurrentUser(c)
	if !ok {
		utils.ErrorResponse(c, http.StatusUnauthorized, "未登录", nil)
		return
	}
	utils.SuccessResponse(c, http.StatusOK, "", gin.H{"theme": user.Theme, "language": user.Language})
}

func UpdateUserTheme(c *gin.Context) {
	user, ok := middleware.GetCurrentUser(c)
	if !ok {
		utils.ErrorResponse(c, http.StatusUnauthorized, "未登录", nil)
		return
	}
	var req struct {
		Theme    string `json:"theme"`
		Language string `json:"language"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "请求参数错误", err)
		return
	}
	if req.Theme != "" {
		user.Theme = req.Theme
	}
	if req.Language != "" {
		user.Language = req.Language
	}
	themeUpdates := map[string]interface{}{}
	if req.Theme != "" {
		themeUpdates["theme"] = req.Theme
	}
	if req.Language != "" {
		themeUpdates["language"] = req.Language
	}
	if len(themeUpdates) == 0 {
		utils.SuccessResponse(c, http.StatusOK, "主题更新成功", gin.H{"theme": user.Theme, "language": user.Language})
		return
	}
	if err := database.GetDB().Model(&models.User{}).Where("id = ?", user.ID).Updates(themeUpdates).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "更新主题失败", err)
		return
	}
	utils.SuccessResponse(c, http.StatusOK, "主题更新成功", gin.H{"theme": user.Theme, "language": user.Language})
}

func GetAdminEmailQueue(c *gin.Context) {
	db := database.GetDB()
	query := db.Model(&models.EmailQueue{})
	page, size, offset := getPagination(c)

	if status := strings.TrimSpace(c.Query("status")); status != "" {
		query = query.Where("status = ?", status)
	}
	if email := strings.TrimSpace(c.Query("email")); email != "" {
		sanitizedEmail := utils.SanitizeSearchKeyword(email)
		escapedEmail := utils.EscapeLikePattern(sanitizedEmail)
		query = query.Where("to_email LIKE ?", "%"+escapedEmail+"%")
	}
	if emailType := strings.TrimSpace(c.Query("email_type")); emailType != "" {
		query = query.Where("email_type = ?", emailType)
	}

	var total int64
	query.Count(&total)
	var emails []models.EmailQueue
	if err := query.Offset(offset).Limit(size).Order("created_at DESC").Find(&emails).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "获取邮件队列失败", err)
		return
	}
	pages := (total + int64(size) - 1) / int64(size)
	if pages < 1 {
		pages = 1
	}
	utils.SuccessResponse(c, http.StatusOK, "", utils.PaginatedList(emails, "emails", total, page, size))
}

func GetEmailQueueStatistics(c *gin.Context) {
	db := database.GetDB()
	var stats struct {
		Total         int64 `json:"total"`
		Pending       int64 `json:"pending"`
		Sent          int64 `json:"sent"`
		Failed        int64 `json:"failed"`
		TotalEmails   int64 `json:"total_emails"`
		PendingEmails int64 `json:"pending_emails"`
		SentEmails    int64 `json:"sent_emails"`
		FailedEmails  int64 `json:"failed_emails"`
	}
	db.Raw(`
		SELECT
			COUNT(*) AS total_emails,
			COALESCE(SUM(CASE WHEN status = ? THEN 1 ELSE 0 END), 0) AS pending_emails,
			COALESCE(SUM(CASE WHEN status = ? THEN 1 ELSE 0 END), 0) AS sent_emails,
			COALESCE(SUM(CASE WHEN status = ? THEN 1 ELSE 0 END), 0) AS failed_emails
		FROM email_queue
	`, "pending", "sent", "failed").Scan(&stats)
	stats.Total = stats.TotalEmails
	stats.Pending = stats.PendingEmails
	stats.Sent = stats.SentEmails
	stats.Failed = stats.FailedEmails
	utils.SuccessResponse(c, http.StatusOK, "", stats)
}

func GetEmailQueueDetail(c *gin.Context) {
	id := c.Param("id")
	var email models.EmailQueue
	if err := database.GetDB().First(&email, id).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			utils.ErrorResponse(c, http.StatusNotFound, "邮件不存在", err)
		} else {
			utils.ErrorResponse(c, http.StatusInternalServerError, "获取邮件详情失败", err)
		}
		return
	}
	utils.SuccessResponse(c, http.StatusOK, "", email)
}

func DeleteEmailFromQueue(c *gin.Context) {
	id := c.Param("id")
	db := database.GetDB()
	var email models.EmailQueue
	if err := db.First(&email, id).Error; err != nil {
		utils.ErrorResponse(c, http.StatusNotFound, "邮件不存在", err)
		return
	}
	if err := db.Delete(&email).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "删除邮件失败", err)
		return
	}
	utils.CreateAuditLogSimple(c, "delete_email_from_queue", "email_queue", email.ID, fmt.Sprintf("管理员操作: 从队列删除邮件 id=%s", id))
	utils.SuccessResponse(c, http.StatusOK, "邮件删除成功", nil)
}

func RetryEmailFromQueue(c *gin.Context) {
	id := c.Param("id")
	db := database.GetDB()
	var email models.EmailQueue
	if err := db.First(&email, id).Error; err != nil {
		utils.ErrorResponse(c, http.StatusNotFound, "邮件不存在", err)
		return
	}
	email.Status = "pending"
	email.RetryCount = 0
	email.ErrorMessage = sql.NullString{Valid: false}
	if err := db.Save(&email).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "重试邮件失败", err)
		return
	}
	utils.SuccessResponse(c, http.StatusOK, "邮件已加入重试队列", nil)
}

func ClearEmailQueue(c *gin.Context) {
	status := c.Query("status")
	db := database.GetDB()
	var result *gorm.DB
	if status != "" {
		result = db.Where("status = ?", status).Delete(&models.EmailQueue{})
	} else {
		result = db.Where("1 = 1").Delete(&models.EmailQueue{})
	}
	if result.Error != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "清空邮件队列失败", result.Error)
		return
	}
	utils.CreateAuditLogSimple(c, "clear_email_queue", "email_queue", 0, fmt.Sprintf("管理员操作: 清空邮件队列 删除 %d 条", result.RowsAffected))
	message := "邮件队列已清空"
	if status != "" {
		message = fmt.Sprintf("已清空 %s 状态的邮件", status)
	}
	utils.SuccessResponse(c, http.StatusOK, message, gin.H{"deleted_count": result.RowsAffected})
}

func GetAdminEmailConfig(c *gin.Context) {
	var configs []models.SystemConfig
	database.GetDB().Where("category = ?", "email").Find(&configs)
	configMap := make(map[string]interface{})
	for _, config := range configs {
		configMap[config.Key] = config.Value
	}
	utils.SuccessResponse(c, http.StatusOK, "", configMap)
}

func GetSoftwareConfig(c *gin.Context) {
	var configs []models.SystemConfig
	database.GetDB().Where("category = ?", "software").Find(&configs)
	configMap := make(map[string]interface{})
	for _, config := range configs {
		configMap[config.Key] = config.Value
	}
	utils.SuccessResponse(c, http.StatusOK, "", configMap)
}


// GetMinClientVersion 返回「最低支持的客户端版本」。
// 由系统配置 software.min_client_version 控制（管理员可随时调整，不需要重新发版）；
// 未配置时返回空串（= 不做强制升级）。
func GetMinClientVersion(c *gin.Context) {
	version := ""
	var cfg models.SystemConfig
	if err := database.GetDB().
		Where("category = ? AND key = ?", "software", "min_client_version").
		First(&cfg).Error; err == nil {
		version = strings.TrimSpace(cfg.Value)
	}
	c.Header("Cache-Control", "public, max-age=300")
	utils.SuccessResponse(c, http.StatusOK, "", gin.H{
		"min_version": version,
	})
}
func GetPaymentConfig(c *gin.Context) {
	db := database.GetDB()
	query := db.Model(&models.PaymentConfig{})

	p := utils.ParsePaginationWithDefaultSize(c, 100)

	var total int64
	query.Count(&total)
	var paymentConfigs []models.PaymentConfig
	if err := query.Offset(p.GetOffset()).Limit(p.Size).Order("created_at DESC").Find(&paymentConfigs).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "获取支付配置列表失败", err)
		return
	}

	type PaymentConfigResponse struct {
		ID                   uint                   `json:"id"`
		PayType              string                 `json:"pay_type"`
		AppID                string                 `json:"app_id,omitempty"`
		MerchantPrivateKey   string                 `json:"merchant_private_key,omitempty"`
		AlipayPublicKey      string                 `json:"alipay_public_key,omitempty"`
		WechatAppID          string                 `json:"wechat_app_id,omitempty"`
		WechatMchID          string                 `json:"wechat_mch_id,omitempty"`
		WechatAPIKey         string                 `json:"wechat_api_key,omitempty"`
		PaypalClientID       string                 `json:"paypal_client_id,omitempty"`
		PaypalSecret         string                 `json:"paypal_secret,omitempty"`
		StripePublishableKey string                 `json:"stripe_publishable_key,omitempty"`
		StripeSecretKey      string                 `json:"stripe_secret_key,omitempty"`
		BankName             string                 `json:"bank_name,omitempty"`
		AccountName          string                 `json:"account_name,omitempty"`
		AccountNumber        string                 `json:"account_number,omitempty"`
		WalletAddress        string                 `json:"wallet_address,omitempty"`
		Status               int                    `json:"status"`
		ReturnURL            string                 `json:"return_url,omitempty"`
		NotifyURL            string                 `json:"notify_url,omitempty"`
		SortOrder            int                    `json:"sort_order"`
		ConfigJSON           map[string]interface{} `json:"config_json,omitempty"`
		CreatedAt            string                 `json:"created_at"`
		UpdatedAt            string                 `json:"updated_at"`
	}

	configsResponse := make([]PaymentConfigResponse, len(paymentConfigs))
	for i, config := range paymentConfigs {
		configsResponse[i] = PaymentConfigResponse{
			ID:                   config.ID,
			PayType:              config.PayType,
			AppID:                safeNullString(config.AppID),
			MerchantPrivateKey:   maskSecret(config.MerchantPrivateKey),
			AlipayPublicKey:      maskSecret(config.AlipayPublicKey),
			WechatAppID:          safeNullString(config.WechatAppID),
			WechatMchID:          safeNullString(config.WechatMchID),
			WechatAPIKey:         maskSecret(config.WechatAPIKey),
			PaypalClientID:       safeNullString(config.PaypalClientID),
			PaypalSecret:         maskSecret(config.PaypalSecret),
			StripePublishableKey: safeNullString(config.StripePublishableKey),
			StripeSecretKey:      maskSecret(config.StripeSecretKey),
			BankName:             safeNullString(config.BankName),
			AccountName:          safeNullString(config.AccountName),
			AccountNumber:        safeNullString(config.AccountNumber),
			WalletAddress:        safeNullString(config.WalletAddress),
			Status:               config.Status,
			ReturnURL:            safeNullString(config.ReturnURL),
			NotifyURL:            safeNullString(config.NotifyURL),
			SortOrder:            config.SortOrder,
			CreatedAt:            utils.FormatBeijingTime(config.CreatedAt),
			UpdatedAt:            utils.FormatBeijingTime(config.UpdatedAt),
		}
		if config.ConfigJSON.Valid {
			var jsonData map[string]interface{}
			if err := json.Unmarshal([]byte(config.ConfigJSON.String), &jsonData); err == nil {
				configsResponse[i].ConfigJSON = jsonData
			}
		}
	}
	utils.SuccessResponse(c, http.StatusOK, "", utils.PaginatedList(configsResponse, "items", total, p.Page, p.Size))
}

func GetUserTrend(c *gin.Context) {
	db := database.GetDB()
	days := 30
	if daysStr := c.Query("days"); daysStr != "" {
		_, _ = fmt.Sscanf(daysStr, "%d", &days) // Ignore error, use default value
	}
	type UserTrend struct {
		Date      string `json:"date"`
		UserCount int64  `json:"user_count"`
	}
	var trends []UserTrend
	startTime := utils.GetBeijingTime().AddDate(0, 0, -days)
	if err := db.Model(&models.User{}).
		Select("DATE(created_at) as date, COUNT(*) as user_count").
		Where("created_at >= ?", startTime).
		Group("DATE(created_at)").
		Order("date ASC").
		Scan(&trends).Error; err != nil {
		utils.LogError("GetUserTrend: query trend", err, nil)
	}
	labels := make([]string, 0)
	data := make([]int64, 0)
	for _, trend := range trends {
		labels = append(labels, trend.Date)
		data = append(data, trend.UserCount)
	}
	utils.SuccessResponse(c, http.StatusOK, "", gin.H{"labels": labels, "data": data})
}

func GetRevenueTrend(c *gin.Context) {
	GetRevenueChart(c)
}

func UpdateEmailConfig(c *gin.Context) {
	var req map[string]interface{}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "请求参数错误", err)
		return
	}
	db := database.GetDB()
	for key, value := range req {
		if err := upsertSystemConfig(db, "email", key, fmt.Sprintf("%v", value)); err != nil {
			utils.LogError("UpdateEmailConfig", err, map[string]interface{}{"key": key})
			utils.CreateBusinessLog(c, "email_config_save_failed", "邮件配置保存失败", "error", map[string]interface{}{"key": key, "reason": err.Error()})
			utils.ErrorResponse(c, http.StatusInternalServerError, "更新配置失败，请稍后重试", err)
			return
		}
	}
	utils.CreateAuditLogSimple(c, "update_email_config", "settings", 0, "管理员操作: 更新邮件配置")
	utils.SuccessResponse(c, http.StatusOK, "邮件配置已更新", nil)
}

func CreatePaymentConfig(c *gin.Context) {
	var req struct {
		PayType              string                 `json:"pay_type" binding:"required"`
		AppID                string                 `json:"app_id"`
		MerchantPrivateKey   string                 `json:"merchant_private_key"`
		AlipayPublicKey      string                 `json:"alipay_public_key"`
		WechatAppID          string                 `json:"wechat_app_id"`
		WechatMchID          string                 `json:"wechat_mch_id"`
		WechatAPIKey         string                 `json:"wechat_api_key"`
		PaypalClientID       string                 `json:"paypal_client_id"`
		PaypalSecret         string                 `json:"paypal_secret"`
		StripePublishableKey string                 `json:"stripe_publishable_key"`
		StripeSecretKey      string                 `json:"stripe_secret_key"`
		BankName             string                 `json:"bank_name"`
		AccountName          string                 `json:"account_name"`
		AccountNumber        string                 `json:"account_number"`
		WalletAddress        string                 `json:"wallet_address"`
		Status               int                    `json:"status"`
		ReturnURL            string                 `json:"return_url"`
		NotifyURL            string                 `json:"notify_url"`
		SortOrder            int                    `json:"sort_order"`
		ConfigJSON           map[string]interface{} `json:"config_json"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "请求参数错误", err)
		return
	}

	baseURL := utils.GetBuildBaseURL(c.Request, database.GetDB())
	if req.NotifyURL == "" {
		notifySuffix := "alipay"
		if req.PayType == "wechat" {
			notifySuffix = "wechat"
		} else if req.PayType == "yipay" || strings.HasPrefix(req.PayType, "yipay_") {
			notifySuffix = "yipay"
		}
		req.NotifyURL = fmt.Sprintf("%s/api/v1/payment/notify/%s", baseURL, notifySuffix)
	}
	if req.ReturnURL == "" {
		req.ReturnURL = fmt.Sprintf("%s/payment/return", baseURL)
	}
	if req.Status == 0 {
		req.Status = 1
	}

	var configJSONStr sql.NullString
	if req.ConfigJSON != nil {
		bytes, _ := json.Marshal(req.ConfigJSON)
		configJSONStr = sql.NullString{String: string(bytes), Valid: true}
	}

	paymentConfig := models.PaymentConfig{
		PayType:              req.PayType,
		AppID:                database.NullString(req.AppID),
		MerchantPrivateKey:   database.NullString(req.MerchantPrivateKey),
		AlipayPublicKey:      database.NullString(req.AlipayPublicKey),
		WechatAppID:          database.NullString(req.WechatAppID),
		WechatMchID:          database.NullString(req.WechatMchID),
		WechatAPIKey:         database.NullString(req.WechatAPIKey),
		PaypalClientID:       database.NullString(req.PaypalClientID),
		PaypalSecret:         database.NullString(req.PaypalSecret),
		StripePublishableKey: database.NullString(req.StripePublishableKey),
		StripeSecretKey:      database.NullString(req.StripeSecretKey),
		BankName:             database.NullString(req.BankName),
		AccountName:          database.NullString(req.AccountName),
		AccountNumber:        database.NullString(req.AccountNumber),
		WalletAddress:        database.NullString(req.WalletAddress),
		Status:               req.Status,
		ReturnURL:            database.NullString(req.ReturnURL),
		NotifyURL:            database.NullString(req.NotifyURL),
		SortOrder:            req.SortOrder,
		ConfigJSON:           configJSONStr,
	}

	if err := database.GetDB().Create(&paymentConfig).Error; err != nil {
		utils.LogError("CreatePaymentConfig", err, nil)
		utils.ErrorResponse(c, http.StatusInternalServerError, "创建支付配置失败", err)
		return
	}
	utils.CreateAuditLogSimple(c, "create_payment_config", "payment_config", paymentConfig.ID, fmt.Sprintf("管理员操作: 创建支付配置 %s", paymentConfig.PayType))

	// 清除支付方式缓存
	go cache_service.NewCacheService().ClearPaymentMethodsCache()

	utils.SuccessResponse(c, http.StatusCreated, "支付配置创建成功", paymentConfig)
}

func UpdatePaymentConfig(c *gin.Context) {
	id := c.Param("id")
	var req struct {
		PayType              string                 `json:"pay_type"`
		AppID                *string                `json:"app_id"`
		MerchantPrivateKey   *string                `json:"merchant_private_key"`
		AlipayPublicKey      *string                `json:"alipay_public_key"`
		WechatAppID          *string                `json:"wechat_app_id"`
		WechatMchID          *string                `json:"wechat_mch_id"`
		WechatAPIKey         *string                `json:"wechat_api_key"`
		PaypalClientID       *string                `json:"paypal_client_id"`
		PaypalSecret         *string                `json:"paypal_secret"`
		StripePublishableKey *string                `json:"stripe_publishable_key"`
		StripeSecretKey      *string                `json:"stripe_secret_key"`
		BankName             *string                `json:"bank_name"`
		AccountName          *string                `json:"account_name"`
		AccountNumber        *string                `json:"account_number"`
		WalletAddress        *string                `json:"wallet_address"`
		Status               int                    `json:"status"`
		ReturnURL            *string                `json:"return_url"`
		NotifyURL            *string                `json:"notify_url"`
		SortOrder            *int                   `json:"sort_order"`
		ConfigJSON           map[string]interface{} `json:"config_json"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.LogError("UpdatePaymentConfig: JSON绑定失败", err, map[string]interface{}{"id": id})
		utils.ErrorResponse(c, http.StatusBadRequest, "请求参数错误", err)
		return
	}

	utils.LogInfo("UpdatePaymentConfig: 收到请求, id=%s, pay_type=%s, config_json不为nil=%v", id, req.PayType, req.ConfigJSON != nil)
	if req.ConfigJSON != nil {
		// 仅记录配置 JSON 的键名，避免密钥类值进入日志
		keys := make([]string, 0, len(req.ConfigJSON))
		for k := range req.ConfigJSON {
			keys = append(keys, k)
		}
		utils.LogInfo("UpdatePaymentConfig: config_json键=%v", keys)
	}

	db := database.GetDB()
	var paymentConfig models.PaymentConfig
	if err := db.First(&paymentConfig, id).Error; err != nil {
		utils.ErrorResponse(c, http.StatusNotFound, "支付配置不存在", err)
		return
	}

	baseURL := utils.GetBuildBaseURL(c.Request, database.GetDB())
	if (req.PayType == "yipay" || strings.HasPrefix(req.PayType, "yipay_")) && req.NotifyURL == nil {
		notifyURL := fmt.Sprintf("%s/api/v1/payment/notify/yipay", baseURL)
		req.NotifyURL = &notifyURL
		utils.LogInfo("易支付回调地址自动生成: %s", notifyURL)
	}

	if req.PayType != "" {
		paymentConfig.PayType = req.PayType
	}
	if req.AppID != nil {
		paymentConfig.AppID = ptrToNullString(req.AppID)
	}
	if req.MerchantPrivateKey != nil && !isMaskedSecret(req.MerchantPrivateKey) {
		paymentConfig.MerchantPrivateKey = ptrToNullString(req.MerchantPrivateKey)
	}
	if req.AlipayPublicKey != nil && !isMaskedSecret(req.AlipayPublicKey) {
		paymentConfig.AlipayPublicKey = ptrToNullString(req.AlipayPublicKey)
	}
	if req.WechatAppID != nil {
		paymentConfig.WechatAppID = ptrToNullString(req.WechatAppID)
	}
	if req.WechatMchID != nil {
		paymentConfig.WechatMchID = ptrToNullString(req.WechatMchID)
	}
	if req.WechatAPIKey != nil && !isMaskedSecret(req.WechatAPIKey) {
		paymentConfig.WechatAPIKey = ptrToNullString(req.WechatAPIKey)
	}
	if req.PaypalClientID != nil {
		paymentConfig.PaypalClientID = ptrToNullString(req.PaypalClientID)
	}
	if req.PaypalSecret != nil && !isMaskedSecret(req.PaypalSecret) {
		paymentConfig.PaypalSecret = ptrToNullString(req.PaypalSecret)
	}
	if req.StripePublishableKey != nil {
		paymentConfig.StripePublishableKey = ptrToNullString(req.StripePublishableKey)
	}
	if req.StripeSecretKey != nil && !isMaskedSecret(req.StripeSecretKey) {
		paymentConfig.StripeSecretKey = ptrToNullString(req.StripeSecretKey)
	}
	if req.BankName != nil {
		paymentConfig.BankName = ptrToNullString(req.BankName)
	}
	if req.AccountName != nil {
		paymentConfig.AccountName = ptrToNullString(req.AccountName)
	}
	if req.AccountNumber != nil {
		paymentConfig.AccountNumber = ptrToNullString(req.AccountNumber)
	}
	if req.WalletAddress != nil {
		paymentConfig.WalletAddress = ptrToNullString(req.WalletAddress)
	}
	if req.Status >= 0 {
		paymentConfig.Status = req.Status
	}
	if req.ReturnURL != nil {
		paymentConfig.ReturnURL = ptrToNullString(req.ReturnURL)
	}
	if req.NotifyURL != nil {
		paymentConfig.NotifyURL = ptrToNullString(req.NotifyURL)
	} else if req.PayType != "" && paymentConfig.NotifyURL.String == "" {
		notifySuffix := "alipay"
		if req.PayType == "wechat" {
			notifySuffix = "wechat"
		} else if req.PayType == "yipay" || strings.HasPrefix(req.PayType, "yipay_") {
			notifySuffix = "yipay"
		}
		paymentConfig.NotifyURL = database.NullString(fmt.Sprintf("%s/api/v1/payment/notify/%s", baseURL, notifySuffix))
	}
	if req.SortOrder != nil {
		paymentConfig.SortOrder = *req.SortOrder
	}
	if req.ConfigJSON != nil {
		bytes, err := json.Marshal(req.ConfigJSON)
		if err != nil {
			utils.LogError("UpdatePaymentConfig: ConfigJSON序列化失败", err, map[string]interface{}{
				"id":          id,
				"config_json": req.ConfigJSON,
			})
			utils.ErrorResponse(c, http.StatusBadRequest, "配置JSON格式错误", err)
			return
		}
		oldConfigJSON := paymentConfig.ConfigJSON.String
		paymentConfig.ConfigJSON = sql.NullString{String: string(bytes), Valid: true}
		utils.LogInfo("UpdatePaymentConfig: 更新ConfigJSON, id=%s, 旧值长度=%d, 新值长度=%d",
			id, len(oldConfigJSON), len(string(bytes)))
	} else {
		utils.LogInfo("UpdatePaymentConfig: ConfigJSON为nil，跳过更新, id=%s", id)
	}

	if err := db.Save(&paymentConfig).Error; err != nil {
		utils.LogError("UpdatePaymentConfig: 数据库保存失败", err, map[string]interface{}{
			"id":                 id,
			"config_json_length": len(paymentConfig.ConfigJSON.String),
		})
		utils.CreateBusinessLog(c, "payment_config_save_failed", "支付配置保存失败", "error", map[string]interface{}{
			"config_id": paymentConfig.ID, "pay_type": paymentConfig.PayType, "reason": err.Error(),
		})
		utils.ErrorResponse(c, http.StatusInternalServerError, "更新支付配置失败", err)
		return
	}

	utils.LogInfo("UpdatePaymentConfig: 保存成功, id=%s, 最终ConfigJSON长度=%d", id, len(paymentConfig.ConfigJSON.String))
	utils.CreateAuditLogSimple(c, "update_payment_config", "payment_config", paymentConfig.ID, fmt.Sprintf("管理员操作: 更新支付配置 id=%s %s", id, paymentConfig.PayType))
	responseData := gin.H{
		"id":                     paymentConfig.ID,
		"pay_type":               paymentConfig.PayType,
		"app_id":                 safeNullString(paymentConfig.AppID),
		"merchant_private_key":   maskSecret(paymentConfig.MerchantPrivateKey),
		"alipay_public_key":      maskSecret(paymentConfig.AlipayPublicKey),
		"wechat_app_id":          safeNullString(paymentConfig.WechatAppID),
		"wechat_mch_id":          safeNullString(paymentConfig.WechatMchID),
		"wechat_api_key":         maskSecret(paymentConfig.WechatAPIKey),
		"paypal_client_id":       safeNullString(paymentConfig.PaypalClientID),
		"paypal_secret":          maskSecret(paymentConfig.PaypalSecret),
		"stripe_publishable_key": safeNullString(paymentConfig.StripePublishableKey),
		"stripe_secret_key":      maskSecret(paymentConfig.StripeSecretKey),
		"bank_name":              safeNullString(paymentConfig.BankName),
		"account_name":           safeNullString(paymentConfig.AccountName),
		"account_number":         safeNullString(paymentConfig.AccountNumber),
		"wallet_address":         safeNullString(paymentConfig.WalletAddress),
		"status":                 paymentConfig.Status,
		"return_url":             safeNullString(paymentConfig.ReturnURL),
		"notify_url":             safeNullString(paymentConfig.NotifyURL),
		"sort_order":             paymentConfig.SortOrder,
		"created_at":             utils.FormatBeijingTime(paymentConfig.CreatedAt),
		"updated_at":             utils.FormatBeijingTime(paymentConfig.UpdatedAt),
	}
	if paymentConfig.ConfigJSON.Valid {
		var jsonData map[string]interface{}
		if err := json.Unmarshal([]byte(paymentConfig.ConfigJSON.String), &jsonData); err == nil {
			responseData["config_json"] = jsonData
		}
	}

	// 清除支付方式缓存
	go cache_service.NewCacheService().ClearPaymentMethodsCache()

	utils.SuccessResponse(c, http.StatusOK, "支付配置更新成功", responseData)
}

func DeletePaymentConfig(c *gin.Context) {
	id := c.Param("id")
	db := database.GetDB()
	var paymentConfig models.PaymentConfig
	if err := db.First(&paymentConfig, id).Error; err != nil {
		utils.ErrorResponse(c, http.StatusNotFound, "支付配置不存在", err)
		return
	}
	if err := db.Delete(&paymentConfig).Error; err != nil {
		utils.LogError("DeletePaymentConfig", err, map[string]interface{}{"id": id})
		utils.ErrorResponse(c, http.StatusInternalServerError, "删除支付配置失败", err)
		return
	}
	utils.CreateAuditLogSimple(c, "delete_payment_config", "payment_config", paymentConfig.ID, fmt.Sprintf("管理员操作: 删除支付配置 id=%s %s", id, paymentConfig.PayType))
	go cache_service.NewCacheService().ClearPaymentMethodsCache()
	utils.SuccessResponse(c, http.StatusOK, "支付配置删除成功", gin.H{"id": paymentConfig.ID})
}

func BulkEnablePaymentConfigs(c *gin.Context) {
	bulkUpdatePaymentConfigStatus(c, 1, "bulk_enable_payment_configs", "批量启用支付配置成功")
}

func BulkDisablePaymentConfigs(c *gin.Context) {
	bulkUpdatePaymentConfigStatus(c, 0, "bulk_disable_payment_configs", "批量禁用支付配置成功")
}

func BulkDeletePaymentConfigs(c *gin.Context) {
	ids, err := parseBatchUintIDs(c, "ids", "payment_config_ids", "config_ids")
	if err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "请求参数错误: 需提供支付配置ID数组", err)
		return
	}

	db := database.GetDB()
	result := db.Where("id IN ?", ids).Delete(&models.PaymentConfig{})
	if result.Error != nil {
		utils.LogError("BulkDeletePaymentConfigs", result.Error, map[string]interface{}{"ids": ids})
		utils.ErrorResponse(c, http.StatusInternalServerError, "批量删除支付配置失败", result.Error)
		return
	}
	if result.RowsAffected == 0 {
		utils.ErrorResponse(c, http.StatusNotFound, "未找到可删除的支付配置", gorm.ErrRecordNotFound)
		return
	}

	utils.CreateAuditLogSimple(c, "bulk_delete_payment_configs", "payment_config", 0,
		fmt.Sprintf("管理员批量删除支付配置: request_count=%d, deleted=%d", len(ids), result.RowsAffected))
	go cache_service.NewCacheService().ClearPaymentMethodsCache()
	utils.SuccessResponse(c, http.StatusOK, "批量删除支付配置成功", gin.H{
		"requested_count": len(ids),
		"deleted_count":   result.RowsAffected,
	})
}

func bulkUpdatePaymentConfigStatus(c *gin.Context, status int, action string, message string) {
	ids, err := parseBatchUintIDs(c, "ids", "payment_config_ids", "config_ids")
	if err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "请求参数错误: 需提供支付配置ID数组", err)
		return
	}

	db := database.GetDB()
	result := db.Model(&models.PaymentConfig{}).Where("id IN ?", ids).Update("status", status)
	if result.Error != nil {
		utils.LogError(action, result.Error, map[string]interface{}{"ids": ids, "status": status})
		utils.ErrorResponse(c, http.StatusInternalServerError, "批量更新支付配置失败", result.Error)
		return
	}
	if result.RowsAffected == 0 {
		utils.ErrorResponse(c, http.StatusNotFound, "未找到可更新的支付配置", gorm.ErrRecordNotFound)
		return
	}

	utils.CreateAuditLogSimple(c, action, "payment_config", 0,
		fmt.Sprintf("管理员批量更新支付配置状态: request_count=%d, updated=%d, status=%d", len(ids), result.RowsAffected, status))
	go cache_service.NewCacheService().ClearPaymentMethodsCache()
	utils.SuccessResponse(c, http.StatusOK, message, gin.H{
		"requested_count": len(ids),
		"updated_count":   result.RowsAffected,
		"status":          status,
	})
}

func getPagination(c *gin.Context) (page int, size int, offset int) {
	p := utils.ParsePagination(c)
	return p.Page, p.Size, p.GetOffset()
}

func parseBatchUintIDs(c *gin.Context, keys ...string) ([]uint, error) {
	raw, err := c.GetRawData()
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("empty request body")
	}

	var ids []uint
	if err := json.Unmarshal(raw, &ids); err == nil && len(ids) > 0 {
		return normalizeUintIDs(ids), nil
	}

	var payload map[string]interface{}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}

	defaultKeys := []string{"ids", "id_list"}
	searchKeys := append([]string{}, keys...)
	searchKeys = append(searchKeys, defaultKeys...)

	for _, key := range searchKeys {
		if val, exists := payload[key]; exists {
			parsed := parseUintIDSlice(val)
			if len(parsed) > 0 {
				return normalizeUintIDs(parsed), nil
			}
		}
	}

	for _, val := range payload {
		parsed := parseUintIDSlice(val)
		if len(parsed) > 0 {
			return normalizeUintIDs(parsed), nil
		}
	}

	return nil, fmt.Errorf("no valid id list in payload")
}

func parseUintIDSlice(val interface{}) []uint {
	rawList, ok := val.([]interface{})
	if !ok {
		return nil
	}
	ids := make([]uint, 0, len(rawList))
	for _, item := range rawList {
		switch v := item.(type) {
		case float64:
			if v > 0 {
				ids = append(ids, uint(v))
			}
		case int:
			if v > 0 {
				ids = append(ids, uint(v))
			}
		case string:
			var parsed uint64
			if _, err := fmt.Sscanf(v, "%d", &parsed); err == nil && parsed > 0 {
				ids = append(ids, uint(parsed))
			}
		}
	}
	return ids
}

func normalizeUintIDs(ids []uint) []uint {
	seen := make(map[uint]struct{}, len(ids))
	result := make([]uint, 0, len(ids))
	for _, id := range ids {
		if id == 0 {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		result = append(result, id)
	}
	return result
}

func upsertSystemConfig(db *gorm.DB, category, key, value string) error {
	var config models.SystemConfig
	err := db.Where("key = ? AND category = ?", key, category).First(&config).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			config = models.SystemConfig{Key: key, Category: category, Value: value}
			ensureSystemConfigMetadata(&config, value)
			return db.Create(&config).Error
		}
		return err
	}
	config.Value = value
	ensureSystemConfigMetadata(&config, value)
	return db.Save(&config).Error
}

func safeNullString(ns sql.NullString) string {
	if ns.Valid {
		return ns.String
	}
	return ""
}

// 支付配置密钥脱敏标记：列表/详情接口不回传真实密钥，仅返回占位符；
// 更新接口收到该占位符时跳过该字段，避免前端回显后误覆盖已保存的密钥。
const maskedSecretValue = "******"

// maskSecret 对非空密钥返回掩码占位符，空值保持为空。
func maskSecret(ns sql.NullString) string {
	if ns.Valid && strings.TrimSpace(ns.String) != "" {
		return maskedSecretValue
	}
	return ""
}

// isMaskedSecret 判断请求中的密钥字段是否为脱敏占位符（即前端未修改，应跳过更新）。
func isMaskedSecret(s *string) bool {
	return s != nil && strings.TrimSpace(*s) == maskedSecretValue
}

func ptrToNullString(s *string) sql.NullString {
	if s == nil {
		return sql.NullString{}
	}
	return database.NullString(*s)
}

// parseUintOrZero 宽松解析数字（后台列表的 id / 关键词搜索用），失败返回 0。
func parseUintOrZero(raw string) uint {
	v, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0
	}
	return uint(v)
}
