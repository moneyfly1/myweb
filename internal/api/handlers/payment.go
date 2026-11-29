package handlers

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strings"

	"cboard-go/internal/core/database"
	"cboard-go/internal/middleware"
	"cboard-go/internal/models"
	"cboard-go/internal/services/cache_service"
	"cboard-go/internal/services/email"
	"cboard-go/internal/services/notification"
	orderServicePkg "cboard-go/internal/services/order"
	"cboard-go/internal/services/payment"
	"cboard-go/internal/utils"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func GetPaymentMethods(c *gin.Context) {
	cacheService := cache_service.NewCacheService()

	// 尝试从缓存获取
	// 查库前取缓存版本号：写回时若管理员刚改过支付配置，丢弃这次写入
	generation := cacheService.PaymentMethodsCacheGeneration()

	if cached, ok := cacheService.GetPaymentMethodsCache(); ok {
		utils.SuccessResponse(c, http.StatusOK, "", cached)
		return
	}

	db := database.GetDB()
	var cfg []models.PaymentConfig
	db.Where("status = ?", 1).Order("sort_order ASC").Find(&cfg)
	res := make([]gin.H, 0)
	mMap := map[string]string{
		"alipay":         "支付宝",
		"wechat":         "微信支付",
		"yipay_alipay":   "易支付-支付宝",
		"yipay_wxpay":    "易支付-微信",
		"yipay_qqpay":    "易支付-QQ钱包",
		"applepay":       "Apple Pay",
		"codepay_alipay": "码支付-支付宝",
		"codepay_wxpay":  "码支付-微信",
		"stripe":         "Stripe 信用卡",
		"paypal":         "PayPal",
		"usdt":           "USDT 加密货币",
	}

	yipaySubTypeMap := map[string]string{
		"alipay": "支付宝",
		"wxpay":  "微信支付",
		"qqpay":  "QQ钱包",
	}

	codepaySubTypeMap := map[string]string{
		"alipay": "支付宝",
		"wxpay":  "微信支付",
	}

	for _, m := range cfg {
		if m.PayType == "yipay" {
			supportedTypes := payment.GetYipaySupportedTypes(&m)
			for _, t := range supportedTypes {
				subTypeKey := fmt.Sprintf("yipay_%s", t)
				subTypeName := yipaySubTypeMap[t]
				if subTypeName == "" {
					subTypeName = t
				}
				res = append(res, gin.H{
					"id":     m.ID,
					"key":    subTypeKey,
					"name":   fmt.Sprintf("易支付-%s", subTypeName),
					"status": m.Status,
				})
			}
		} else if strings.HasPrefix(m.PayType, "yipay_") {
			name := mMap[m.PayType]
			if name == "" {
				name = m.PayType
			}
			res = append(res, gin.H{
				"id":     m.ID,
				"key":    m.PayType,
				"name":   name,
				"status": m.Status,
			})
		} else if m.PayType == "codepay" {
			supportedTypes := payment.GetCodepaySupportedTypes(&m)
			for _, t := range supportedTypes {
				subTypeKey := fmt.Sprintf("codepay_%s", t)
				subTypeName := codepaySubTypeMap[t]
				if subTypeName == "" {
					subTypeName = t
				}
				res = append(res, gin.H{
					"id":     m.ID,
					"key":    subTypeKey,
					"name":   fmt.Sprintf("码支付-%s", subTypeName),
					"status": m.Status,
				})
			}
		} else if strings.HasPrefix(m.PayType, "codepay_") {
			name := mMap[m.PayType]
			if name == "" {
				name = m.PayType
			}
			res = append(res, gin.H{
				"id":     m.ID,
				"key":    m.PayType,
				"name":   name,
				"status": m.Status,
			})
		} else {
			name := mMap[m.PayType]
			if name == "" {
				name = m.PayType
			}
			res = append(res, gin.H{
				"id":     m.ID,
				"key":    m.PayType,
				"name":   name,
				"status": m.Status,
			})
		}
	}

	// 转换为 []map[string]interface{} 以便缓存
	cacheData := make([]map[string]interface{}, len(res))
	for i, item := range res {
		cacheData[i] = map[string]interface{}(item)
	}

	// 同步写回缓存（带版本校验）。此前异步写会与"改支付配置后清缓存"乱序，
	// 把停用前的旧列表写回并缓存 1 小时。
	if _, err := cacheService.SetPaymentMethodsCacheIfUnchanged(generation, cacheData); err != nil {
		utils.LogError("GetPaymentMethods: 写入支付方式缓存失败", err, nil)
	}

	utils.SuccessResponse(c, http.StatusOK, "", res)
}

func CreatePayment(c *gin.Context) {
	u, _ := middleware.GetCurrentUser(c)
	var req struct {
		OrderID         uint `json:"order_id"`
		PaymentMethodID uint `json:"payment_method_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.ErrorResponse(c, http.StatusBadRequest, "参数错误", err)
		return
	}
	db := database.GetDB()
	var order models.Order
	if err := db.Where("id = ? AND user_id = ?", req.OrderID, u.ID).First(&order).Error; err != nil {
		utils.ErrorResponse(c, http.StatusNotFound, "订单不存在", err)
		return
	}
	if order.Status != "pending" {
		utils.ErrorResponse(c, http.StatusBadRequest, "订单不可支付", nil)
		return
	}
	var cfg models.PaymentConfig
	if err := db.First(&cfg, req.PaymentMethodID).Error; err != nil || cfg.Status != 1 {
		utils.ErrorResponse(c, http.StatusNotFound, "支付方式无效", err)
		return
	}
	amount := order.Amount
	if order.AmountDueOnline.Valid {
		amount = order.AmountDueOnline.Float64
	}
	if amount <= 0.01 {
		if _, err := orderServicePkg.NewOrderService().FinalizePaidOrder(order.OrderNo, orderServicePkg.FinalizePaidOrderOptions{
			PaymentMethodName: "优惠抵扣",
			IPAddress:         utils.GetRealClientIP(c),
		}); err != nil {
			utils.ErrorResponse(c, http.StatusInternalServerError, "处理订单失败", err)
			return
		}
		utils.SuccessResponse(c, http.StatusOK, "支付成功", gin.H{
			"order_no": order.OrderNo,
			"status":   "paid",
			"amount":   0,
		})
		return
	}
	if cfg.PayType != "" && !order.PaymentMethodID.Valid {
		order.PaymentMethodID = database.NullInt64(utils.MustSafeUintToInt64(cfg.ID))
		if !order.PaymentMethodName.Valid || strings.TrimSpace(order.PaymentMethodName.String) == "" {
			order.PaymentMethodName = database.NullString(cfg.PayType)
		}
		if err := db.Model(&order).Updates(map[string]interface{}{
			"payment_method_id":   order.PaymentMethodID,
			"payment_method_name": order.PaymentMethodName,
		}).Error; err != nil {
			utils.LogError("CreatePayment: update order payment method failed", err, map[string]interface{}{"order_no": order.OrderNo})
		}
	}

	// 金额统一以元存储（与 Order.Amount 一致）
	tx := models.PaymentTransaction{
		OrderID:         order.ID,
		UserID:          u.ID,
		PaymentMethodID: cfg.ID,
		Amount:          amount,
		Currency:        "CNY",
		Status:          "pending",
	}
	if err := db.Create(&tx).Error; err != nil {
		utils.ErrorResponse(c, http.StatusInternalServerError, "创建支付交易失败", err)
		return
	}

	paymentURL, err := generatePaymentURL(db, &order, &cfg, cfg.PayType, amount)
	if err != nil {
		if failedOrder, markErr := orderServicePkg.NewOrderService().MarkPendingOrderStatus(order.OrderNo, u.ID, "failed"); markErr != nil {
			utils.LogError("CreatePayment: mark order failed after payment link error", markErr, map[string]interface{}{
				"order_no": order.OrderNo,
			})
		} else if failedOrder != nil {
			order = *failedOrder
		}
		utils.ErrorResponse(c, http.StatusInternalServerError, "创建支付链接失败", err)
		return
	}

	utils.SuccessResponse(c, http.StatusOK, "", gin.H{
		"transaction_id":        tx.ID,
		"amount":                amount,
		"final_amount":          amount,
		"actual_payment_amount": amount,
		"order_no":              order.OrderNo,
		"status":                order.Status,
		"payment_url":           paymentURL,
		"payment_qr_code":       paymentURL,
		"payment_method":        cfg.PayType,
	})
}

func parseCallbackAmount(paymentType string, params map[string]string) (float64, bool) {
	var callbackAmount float64
	if paymentType == "alipay" || paymentType == "applepay" {
		if amountStr := params["total_amount"]; amountStr != "" {
			_, _ = fmt.Sscanf(amountStr, "%f", &callbackAmount)
			return callbackAmount, true
		}
		if amountStr := params["amount"]; amountStr != "" {
			_, _ = fmt.Sscanf(amountStr, "%f", &callbackAmount)
			return callbackAmount, true
		}
		return 0, false
	}

	if paymentType == "wechat" {
		if amountStr := params["total_fee"]; amountStr != "" {
			var amountInCents int
			_, _ = fmt.Sscanf(amountStr, "%d", &amountInCents)
			return float64(amountInCents) / 100.0, true
		}
		return 0, false
	}

	if strings.HasPrefix(paymentType, "yipay") || strings.HasPrefix(paymentType, "codepay") {
		amountStr := params["money"]
		if amountStr == "" {
			amountStr = params["price"]
		}
		if amountStr == "" {
			amountStr = params["amount"]
		}
		if amountStr != "" {
			_, _ = fmt.Sscanf(amountStr, "%f", &callbackAmount)
			return callbackAmount, true
		}
	}

	return 0, false
}

func amountMatches(expected, actual float64) bool {
	return actual >= expected-0.01 && actual <= expected+0.01
}

func isAsyncAckPaymentType(paymentType string) bool {
	return paymentType == "yipay" || strings.HasPrefix(paymentType, "yipay_") ||
		paymentType == "codepay" || strings.HasPrefix(paymentType, "codepay_")
}

func paymentCallbackAck(c *gin.Context, paymentType string, success bool, message string) {
	if paymentType == "wechat" {
		returnCode := "SUCCESS"
		returnMsg := "OK"
		if !success {
			returnCode = "FAIL"
			returnMsg = message
			if returnMsg == "" {
				returnMsg = "处理失败"
			}
		}
		c.Header("Content-Type", "text/xml; charset=utf-8")
		c.String(http.StatusOK, "<xml><return_code><![CDATA[%s]]></return_code><return_msg><![CDATA[%s]]></return_msg></xml>", returnCode, returnMsg)
		return
	}
	if isAsyncAckPaymentType(paymentType) {
		if success {
			c.String(http.StatusOK, "success")
		} else {
			c.String(http.StatusOK, "fail")
		}
		return
	}
	if success {
		c.String(http.StatusOK, "success")
		return
	}
	c.String(http.StatusInternalServerError, message)
}

func parseXMLPaymentParams(body []byte) (map[string]string, error) {
	params := make(map[string]string)
	decoder := xml.NewDecoder(strings.NewReader(string(body)))
	var currentKey string
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := token.(type) {
		case xml.StartElement:
			currentKey = t.Name.Local
		case xml.CharData:
			if currentKey != "" && currentKey != "xml" {
				value := strings.TrimSpace(string(t))
				if value != "" {
					params[currentKey] = value
				}
			}
		case xml.EndElement:
			if currentKey == t.Name.Local {
				currentKey = ""
			}
		}
	}
	return params, nil
}

func updatePaymentTransactionTx(tx *gorm.DB, orderID uint, userID uint, amount float64, externalTransactionID string, paymentMethodID uint, callbackData string, transactionID string) error {
	var paymentTx models.PaymentTransaction
	query := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("status IN ?", []string{"pending", "failed"})
	if orderID > 0 {
		query = query.Where("order_id = ?", orderID)
	} else if transactionID != "" {
		query = query.Where("order_id = ? AND transaction_id = ?", 0, transactionID)
	} else {
		// amount 单位与 PaymentTransaction.Amount 一致（元）
		query = query.Where("order_id = ? AND user_id = ? AND amount = ?", 0, userID, amount)
	}
	if paymentMethodID > 0 {
		query = query.Where("payment_method_id = ?", paymentMethodID)
	}
	if err := query.Order("created_at DESC").First(&paymentTx).Error; err != nil {
		return err
	}
	paymentTx.Status = "success"
	if externalTransactionID != "" {
		paymentTx.ExternalTransactionID = database.NullString(externalTransactionID)
	}
	if callbackData != "" {
		paymentTx.CallbackData = database.NullString(callbackData)
	}
	if err := tx.Save(&paymentTx).Error; err != nil {
		return err
	}

	// 同一订单的其它 pending/failed 交易被本次成功交易取代，标记为 cancelled，
	// 避免旧交易永久滞留 pending 造成幽灵待支付记录。
	if orderID > 0 {
		if err := tx.Model(&models.PaymentTransaction{}).
			Where("order_id = ? AND id <> ? AND status IN ?", orderID, paymentTx.ID, []string{"pending", "failed"}).
			Update("status", "cancelled").Error; err != nil {
			utils.LogErrorMsg("标记被取代的支付交易失败: %v", err)
		}
	}
	return nil
}

func processPaidRecharge(db *gorm.DB, orderNo string, paymentType string, paymentConfigID uint, externalTransactionID string, params map[string]string, ipAddress string) (*models.RechargeRecord, error) {
	var result models.RechargeRecord
	var freshUser models.User
	paidNow := false
	callbackData := ""
	if data, err := json.Marshal(params); err == nil {
		callbackData = string(data)
	}

	err := db.Transaction(func(tx *gorm.DB) error {
		var recharge models.RechargeRecord
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("order_no = ?", orderNo).First(&recharge).Error; err != nil {
			return err
		}

		if recharge.Status == "paid" {
			result = recharge
			return nil
		}
		if recharge.Status != "pending" && recharge.Status != "failed" {
			return fmt.Errorf("充值订单状态不允许入账: %s", recharge.Status)
		}

		if callbackAmount, ok := parseCallbackAmount(paymentType, params); ok {
			if !amountMatches(recharge.Amount, callbackAmount) {
				return fmt.Errorf("充值金额不匹配: 预期%.2f元, 回调%.2f元", recharge.Amount, callbackAmount)
			}
		} else {
			utils.LogWarn("PaymentNotify: unable to verify recharge amount for payment type: %+v", map[string]interface{}{
				"order_no":     orderNo,
				"payment_type": paymentType,
			})
		}

		recharge.Status = "paid"
		recharge.PaidAt = database.NullTime(utils.GetBeijingTime())
		if externalTransactionID != "" {
			recharge.PaymentTransactionID = database.NullString(externalTransactionID)
		}
		if !recharge.PaymentMethod.Valid || recharge.PaymentMethod.String == "" {
			recharge.PaymentMethod = database.NullString(paymentType)
		}
		if err := tx.Save(&recharge).Error; err != nil {
			return err
		}

		if err := updatePaymentTransactionTx(tx, 0, recharge.UserID, recharge.Amount, externalTransactionID, paymentConfigID, callbackData, orderNo); err != nil {
			if fallbackErr := updatePaymentTransactionTx(tx, 0, recharge.UserID, recharge.Amount, externalTransactionID, paymentConfigID, callbackData, ""); fallbackErr != nil {
				utils.LogWarn("PaymentNotify: payment transaction not found for recharge: %+v", map[string]interface{}{
					"order_no": orderNo,
					"user_id":  recharge.UserID,
					"amount":   recharge.Amount,
				})
			}
		}

		var user models.User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&user, recharge.UserID).Error; err != nil {
			return err
		}
		oldBalance := user.Balance
		if err := tx.Model(&models.User{}).Where("id = ?", user.ID).
			Update("balance", gorm.Expr("balance + ?", recharge.Amount)).Error; err != nil {
			return err
		}
		if err := tx.First(&freshUser, user.ID).Error; err != nil {
			return err
		}

		rechargeID := uint(recharge.ID)
		userID := user.ID
		if err := utils.CreateBalanceLogWithDB(
			tx,
			user.ID,
			"recharge",
			recharge.Amount,
			oldBalance,
			freshUser.Balance,
			nil,
			&rechargeID,
			fmt.Sprintf("充值成功，订单号: %s", orderNo),
			"user",
			&userID,
			ipAddress,
		); err != nil {
			return err
		}

		result = recharge
		paidNow = true
		return nil
	})

	if err == nil && paidNow && result.ID > 0 && result.Status == "paid" {
		sendRechargePaidNotifications(db, &result, &freshUser, paymentType)
	}

	return &result, err
}

func sendRechargePaidNotifications(db *gorm.DB, recharge *models.RechargeRecord, user *models.User, paymentType string) {
	if recharge == nil || recharge.ID == 0 || user == nil || user.ID == 0 {
		return
	}

	paymentMethod := paymentType
	if recharge.PaymentMethod.Valid && recharge.PaymentMethod.String != "" {
		paymentMethod = recharge.PaymentMethod.String
	}
	if paymentMethod == "" {
		paymentMethod = "在线支付"
	}
	paymentTime := utils.FormatBeijingTime(utils.GetBeijingTime())
	if recharge.PaidAt.Valid {
		paymentTime = utils.FormatBeijingTime(recharge.PaidAt.Time)
	}

	data := map[string]interface{}{
		"order_no":       recharge.OrderNo,
		"username":       user.Username,
		"email":          user.Email,
		"amount":         recharge.Amount,
		"balance":        user.Balance,
		"payment_method": paymentMethod,
		"payment_time":   paymentTime,
	}

	emailService := email.NewEmailService()
	templateBuilder := email.NewEmailTemplateBuilder()
	if notification.ShouldSendCustomerNotificationToUser(user, "recharge_paid", notification.ChannelEmail) {
		content := templateBuilder.GetAdminNotificationTemplate("recharge_paid", "充值到账通知", "您的充值已到账。", data)
		if err := emailService.QueueEmail(user.Email, "充值到账通知", content, "recharge_success"); err != nil {
			utils.LogErrorMsg("sendRechargePaidNotifications: 充值到账邮件失败: order_no=%s, email=%s, error=%v", recharge.OrderNo, user.Email, err)
		}
	}

	notificationService := notification.NewNotificationService()
	if notification.ShouldSendCustomerNotificationToUser(user, "recharge_paid", notification.ChannelSystem) {
		content := fmt.Sprintf("您的充值 ¥%.2f 已到账，当前余额 ¥%.2f。", recharge.Amount, user.Balance)
		if err := notificationService.CreateUserSystemNotification(user, "recharge_paid", "充值到账", content); err != nil {
			utils.LogErrorMsg("sendRechargePaidNotifications: 充值站内通知失败: order_no=%s, user_id=%d, error=%v", recharge.OrderNo, user.ID, err)
		}
	}

	if err := notificationService.SendAdminNotification("recharge_paid", data); err != nil {
		utils.LogErrorMsg("sendRechargePaidNotifications: 管理员充值通知失败: order_no=%s, error=%v", recharge.OrderNo, err)
	}

	if db != nil {
		utils.LogInfo("sendRechargePaidNotifications: 充值通知处理完成: order_no=%s", recharge.OrderNo)
	}
}

// parseNotifyParams 解析回调参数：按 Content-Type 读取 POST body（form / multipart / json / xml），
// 再合并 URL Query 参数，并修正重复参数（平台可能在 return_url 中自动追加同名参数）。
func parseNotifyParams(c *gin.Context, paymentType string) map[string]string {
	params := make(map[string]string)

	if c.Request.Method == "POST" {
		contentType := c.Request.Header.Get("Content-Type")
		if strings.Contains(contentType, "application/x-www-form-urlencoded") {
			if err := c.Request.ParseForm(); err == nil {
				for k, v := range c.Request.PostForm {
					if len(v) > 0 {
						params[k] = v[0]
					}
				}
			}
		} else if strings.Contains(contentType, "multipart/form-data") {
			if err := c.Request.ParseMultipartForm(32 << 20); err == nil { // 32MB max
				if c.Request.MultipartForm != nil && c.Request.MultipartForm.Value != nil {
					for k, v := range c.Request.MultipartForm.Value {
						if len(v) > 0 {
							params[k] = v[0]
						}
					}
				}
			}
		} else if strings.Contains(contentType, "application/json") {
			var jsonParams map[string]interface{}
			if err := c.ShouldBindJSON(&jsonParams); err == nil {
				for k, v := range jsonParams {
					if str, ok := v.(string); ok {
						params[k] = str
					} else {
						params[k] = fmt.Sprintf("%v", v)
					}
				}
			}
		} else if strings.Contains(contentType, "xml") {
			if body, err := io.ReadAll(c.Request.Body); err == nil && len(body) > 0 {
				if xmlParams, parseErr := parseXMLPaymentParams(body); parseErr == nil {
					for k, v := range xmlParams {
						params[k] = v
					}
				} else {
					utils.LogError("PaymentNotify: XML参数解析失败", parseErr, map[string]interface{}{
						"payment_type": paymentType,
					})
				}
			}
		}
	}

	// 处理 GET 请求参数（包括同步回调以及附带在URL上的参数）
	for k, v := range c.Request.URL.Query() {
		if len(v) > 0 {
			paramValue := v[0]
			// 如果参数值包含逗号，说明可能是重复参数，取第一个
			if strings.Contains(paramValue, ",") {
				paramValue = strings.Split(paramValue, ",")[0]
				utils.LogWarn("PaymentNotify: 检测到参数 %s 包含逗号，已修正为: %s", k, paramValue)
			}
			// 如果参数已存在且值不同，取第一个（避免重复参数，优先使用POST Body中的参数）
			if existingVal, exists := params[k]; exists && existingVal != paramValue {
				utils.LogWarn("PaymentNotify: 检测到重复参数 %s，原值=%s，新值=%s，使用原值", k, existingVal, paramValue)
			} else if !exists {
				params[k] = paramValue
			}
		}
	}

	utils.LogInfo("PaymentNotify: 回调参数解析完成 payment_type=%s params_count=%d", paymentType, len(params))

	return params
}

// resolveNotifyPaymentConfig 查询启用的支付配置。
// ok=false 表示已写出「支付配置不存在」的响应，调用方应立即返回。
func resolveNotifyPaymentConfig(c *gin.Context, db *gorm.DB, paymentType string) (models.PaymentConfig, bool) {
	paymentConfig, err := utils.FindEnabledPaymentConfig(db, paymentType)
	if err != nil {
		// Fallback: codepay 与 yipay 使用相同协议族，后台配置的 notify_url
		// 可能因历史原因使用 /yipay 路径，而数据库 pay_type 为 codepay（反之亦然）。
		// 当前次查询失败时尝试互查对方类型，确保回调不会被误拒。
		fallbackType := ""
		if paymentType == "yipay" || strings.HasPrefix(paymentType, "yipay_") {
			fallbackType = "codepay"
		} else if paymentType == "codepay" || strings.HasPrefix(paymentType, "codepay_") {
			fallbackType = "yipay"
		}
		if fallbackType != "" {
			utils.LogInfo("PaymentNotify: payment config not found for %s, trying fallback %s", paymentType, fallbackType)
			paymentConfig, err = utils.FindEnabledPaymentConfig(db, fallbackType)
		}
	}
	if err != nil {
		utils.LogError("PaymentNotify: payment config not found", err, map[string]interface{}{
			"payment_type": paymentType,
		})
		c.String(http.StatusBadRequest, "支付配置不存在")
		return models.PaymentConfig{}, false
	}

	utils.LogInfo("PaymentNotify: 找到支付配置 - payment_type=%s, config_id=%d, config_pay_type=%s",
		paymentType, paymentConfig.ID, paymentConfig.PayType)

	return paymentConfig, true
}

// verifyNotifySign 按数据库中的实际 pay_type 分发验签。
// verified=false 且 ok=true 表示验签不通过；ok=false 表示已写出错误响应（不支持的类型 / 验签失败），
// 两种情况调用方都应立即返回，不再继续履约。
func verifyNotifySign(c *gin.Context, paymentType string, paymentConfig models.PaymentConfig, effectivePayType string, params map[string]string) (verified bool, ok bool) {
	switch {
	case effectivePayType == "alipay":
		alipayService, err := payment.NewAlipayService(&paymentConfig)
		if err == nil {
			verified = alipayService.VerifyNotify(params)
		}
	case effectivePayType == "wechat":
		wechatService, err := payment.NewWechatService(&paymentConfig)
		if err == nil {
			verified = wechatService.VerifyNotify(params)
		}
	case effectivePayType == "applepay":
		applePayService, err := payment.NewApplePayService(&paymentConfig)
		if err == nil {
			verified = applePayService.VerifyNotify(params)
		}
	case effectivePayType == "yipay" || strings.HasPrefix(effectivePayType, "yipay_"):
		yipayService, err := payment.NewYipayService(&paymentConfig)
		if err != nil {
			utils.LogError("PaymentNotify: 创建易支付服务失败", err, map[string]interface{}{
				"payment_type": paymentType,
			})
		} else {
			verified = yipayService.VerifyNotify(params)
			utils.LogInfo("PaymentNotify: 易支付签名验证结果 - verified=%v, payment_type=%s", verified, paymentType)
		}
	case effectivePayType == "codepay" || strings.HasPrefix(effectivePayType, "codepay_"):
		codepayService, err := payment.NewCodepayService(&paymentConfig)
		if err != nil {
			utils.LogError("PaymentNotify: 创建码支付服务失败", err, map[string]interface{}{
				"payment_type": paymentType,
			})
		} else {
			verified = codepayService.VerifyNotify(params)
			utils.LogInfo("PaymentNotify: 码支付签名验证结果 - verified=%v, payment_type=%s, order_no=%s", verified, paymentType, params["out_trade_no"])
		}
	case effectivePayType == "stripe":
		// Stripe 通过 Webhook 回调（POST /api/v1/payment/notify/stripe），不走表单参数
		verified = true
	case effectivePayType == "paypal":
		// PayPal 通过 Webhook 回调（POST /api/v1/payment/notify/paypal），不走表单参数
		verified = true
	case effectivePayType == "usdt":
		// 安全修复：原先这里无条件 verified=true，任意人伪造 POST 回调即可把订单标记已支付。
		// 项目内并没有"独立确认接口"（全仓库无该实现），因此在补充链上/签名校验之前一律拒绝。
		verified = false
		utils.CreateBusinessLog(c, "payment_callback_usdt_rejected", "USDT 回调缺少签名校验，已拒绝", "warning", map[string]interface{}{
			"out_trade_no": params["out_trade_no"],
		})
	default:
		utils.LogError("PaymentNotify: unsupported effective pay_type", nil, map[string]interface{}{
			"effective_pay_type": effectivePayType,
			"url_type":           paymentType,
		})
		c.String(http.StatusBadRequest, "不支持的支付方式")
		return false, false
	}

	if !verified {
		utils.LogError("PaymentNotify: signature verification failed", nil, map[string]interface{}{
			"payment_type": paymentType,
			"order_no":     params["out_trade_no"],
			"params_count": len(params),
		})
		utils.CreateBusinessLog(c, "payment_callback_signature_failed", "支付回调签名验证失败（疑似伪造或篡改）", "error", map[string]interface{}{
			"payment_type": paymentType,
			"order_no":     params["out_trade_no"],
		})
		paymentCallbackAck(c, paymentType, false, "签名验证失败")
		return false, false
	}

	return verified, true
}

// resolveNotifyOrderNo 解析订单号与外部交易号，并修正平台重复追加的同名参数。
func resolveNotifyOrderNo(params map[string]string) (orderNo string, externalTransactionID string) {
	orderNo = params["out_trade_no"]
	if orderNo == "" {
		orderNo = params["order_id"] // 兼容部分码支付平台
	}
	if orderNo == "" {
		orderNo = params["out_trade_id"]
	}

	// 处理订单号参数重复的情况（易支付平台可能会在 return_url 中自动添加参数）
	if orderNo != "" && strings.Contains(orderNo, ",") {
		// 如果订单号包含逗号，说明参数重复了，取第一个
		orderNo = strings.Split(orderNo, ",")[0]
		utils.LogWarn("PaymentNotify: 检测到重复的订单号参数，已修正为: %s", orderNo)
	}
	externalTransactionID = params["trade_no"]
	if externalTransactionID == "" {
		externalTransactionID = params["pay_no"] // 兼容部分码支付平台
	}
	if externalTransactionID == "" {
		externalTransactionID = params["transaction_id"] // 微信支付交易号
	}
	// 处理交易号参数重复的情况
	if externalTransactionID != "" && strings.Contains(externalTransactionID, ",") {
		externalTransactionID = strings.Split(externalTransactionID, ",")[0]
		utils.LogWarn("PaymentNotify: 检测到重复的交易号参数，已修正为: %s", externalTransactionID)
	}

	return orderNo, externalTransactionID
}

// checkNotifyTradeStatus 按支付平台判定交易状态是否成功。
// proceed=false 表示已按平台要求回复（视为已处理完成），调用方应立即返回。
func checkNotifyTradeStatus(c *gin.Context, paymentType string, orderNo string, params map[string]string) bool {
	if paymentType == "yipay" || strings.HasPrefix(paymentType, "yipay_") ||
		paymentType == "codepay" || strings.HasPrefix(paymentType, "codepay_") {
		tradeStatus := params["trade_status"]
		if tradeStatus == "" {
			tradeStatus = params["status"]
		}

		if tradeStatus == "TRADE_FREEZE" {
			utils.LogWarn("PaymentNotify: yipay trade frozen: %+v", map[string]interface{}{
				"payment_type": paymentType,
				"order_no":     orderNo,
				"trade_status": tradeStatus,
			})
			c.String(http.StatusOK, "success")
			return false
		}

		if tradeStatus == "TRADE_UNFREEZE" {
			utils.LogInfo("PaymentNotify: yipay trade unfrozen: %+v", map[string]interface{}{
				"payment_type": paymentType,
				"order_no":     orderNo,
				"trade_status": tradeStatus,
			})
			c.String(http.StatusOK, "success")
			return false
		}

		// 兼容不同平台的成功状态标识：TRADE_SUCCESS, SUCCESS, 1, 2, 200，或者如果平台不传状态字段也视为成功（依赖签名）
		if tradeStatus != "TRADE_SUCCESS" && tradeStatus != "SUCCESS" && tradeStatus != "1" && tradeStatus != "2" && tradeStatus != "200" && tradeStatus != "" {
			utils.LogWarn("PaymentNotify: yipay trade status not success: %+v", map[string]interface{}{
				"payment_type": paymentType,
				"order_no":     orderNo,
				"trade_status": tradeStatus,
			})
			c.String(http.StatusOK, "success")
			return false
		}

		utils.LogInfo("PaymentNotify: 支付订单状态为成功，继续处理 - order_no=%s, trade_status=%s", orderNo, tradeStatus)
	}

	if paymentType == "alipay" {
		tradeStatus := params["trade_status"]
		if tradeStatus != "TRADE_SUCCESS" && tradeStatus != "TRADE_FINISHED" {
			utils.LogError("PaymentNotify: trade status not success", nil, map[string]interface{}{
				"payment_type": paymentType,
				"order_no":     orderNo,
				"trade_status": tradeStatus,
			})
			c.String(http.StatusOK, "success")
			return false
		}
	}

	if paymentType == "wechat" {
		returnCode := params["return_code"]
		resultCode := params["result_code"]
		if (returnCode != "" && returnCode != "SUCCESS") || (resultCode != "" && resultCode != "SUCCESS") {
			utils.LogWarn("PaymentNotify: wechat trade status not success: %+v", map[string]interface{}{
				"payment_type": paymentType,
				"order_no":     orderNo,
				"return_code":  returnCode,
				"result_code":  resultCode,
			})
			paymentCallbackAck(c, paymentType, true, "OK")
			return false
		}
	}

	return true
}

// resolveNotifyOrder 校验订单号并定位订单或充值记录。
// isRecharge=true 表示命中充值记录；ok=false 表示已写出错误响应，调用方应立即返回。
func resolveNotifyOrder(c *gin.Context, db *gorm.DB, paymentType string, orderNo string, externalTransactionID string) (order *models.Order, isRecharge bool, ok bool) {
	if orderNo == "" {
		utils.LogError("PaymentNotify: missing order number", nil, map[string]interface{}{
			"payment_type": paymentType,
		})
		c.String(http.StatusBadRequest, "订单号不存在")
		return nil, false, false
	}

	utils.LogInfo("PaymentNotify: 收到支付回调 - payment_type=%s, order_no=%s, external_transaction_id=%s",
		paymentType, orderNo, externalTransactionID)

	var recharge models.RechargeRecord
	order = &models.Order{}

	if err := db.Preload("Package").Where("order_no = ?", orderNo).First(order).Error; err != nil {
		if err2 := db.Where("order_no = ?", orderNo).First(&recharge).Error; err2 == nil {
			isRecharge = true
		} else {
			utils.LogError("PaymentNotify: order or recharge not found", err, map[string]interface{}{
				"order_no": orderNo,
			})
			utils.CreateBusinessLog(c, "payment_callback_order_not_found", "支付回调订单或充值记录不存在", "error", map[string]interface{}{
				"order_no": orderNo, "payment_type": paymentType,
			})
			paymentCallbackAck(c, paymentType, false, "订单或充值记录不存在")
			return nil, false, false
		}
	}

	return order, isRecharge, true
}

// applyRechargePayment 处理充值回调入账并回复平台。
func applyRechargePayment(c *gin.Context, db *gorm.DB, paymentType string, orderNo string, externalTransactionID string, paymentConfigID uint, params map[string]string) {
	processedRecharge, err := processPaidRecharge(db, orderNo, paymentType, paymentConfigID, externalTransactionID, params, utils.GetRealClientIP(c))
	if err != nil {
		utils.LogError("PaymentNotify: failed to process recharge transaction", err, map[string]interface{}{
			"order_no": orderNo,
		})
		utils.CreateBusinessLog(c, "payment_callback_process_failed", "支付回调处理失败（充值入账失败）", "error", map[string]interface{}{
			"order_no": orderNo, "payment_type": paymentType, "reason": err.Error(),
		})
		paymentCallbackAck(c, paymentType, false, "处理失败")
		return
	}

	utils.LogInfo("PaymentNotify: 充值回调处理成功 - order_no=%s, user_id=%d, amount=%.2f, payment_type=%s",
		orderNo, processedRecharge.UserID, processedRecharge.Amount, paymentType)

	utils.CreateBusinessLog(c, "payment_callback_success", "支付回调处理成功（充值）", "info", map[string]interface{}{
		"order_no":     orderNo,
		"amount":       processedRecharge.Amount,
		"payment_type": paymentType,
	})

	paymentCallbackAck(c, paymentType, true, "OK")
}

// applyOrderPayment 校验回调金额、履约订单、发送通知并回复平台。
func applyOrderPayment(c *gin.Context, db *gorm.DB, order *models.Order, paymentType string, orderNo string, externalTransactionID string, paymentConfigID uint, params map[string]string) {
	if callbackAmount, amountVerified := parseCallbackAmount(paymentType, params); amountVerified {
		expectedAmount := order.Amount
		if order.AmountDueOnline.Valid {
			expectedAmount = order.AmountDueOnline.Float64
		}

		if !amountMatches(expectedAmount, callbackAmount) {
			utils.LogError("PaymentNotify: amount mismatch", nil, map[string]interface{}{
				"order_no":        orderNo,
				"payment_type":    paymentType,
				"expected_amount": expectedAmount,
				"callback_amount": callbackAmount,
			})
			utils.CreateBusinessLog(c, "payment_callback_amount_mismatch", "支付回调订单金额与实付不一致", "error", map[string]interface{}{
				"order_no": orderNo, "payment_type": paymentType, "expected": expectedAmount, "callback_amount": callbackAmount,
			})
			c.String(http.StatusBadRequest, "订单金额不匹配")
			return
		}
	} else {
		utils.LogWarn("PaymentNotify: unable to verify order amount for payment type: %+v", map[string]interface{}{
			"order_no":     orderNo,
			"payment_type": paymentType,
		})
	}

	callbackData := ""
	if data, err := json.Marshal(params); err == nil {
		callbackData = string(data)
	}
	orderService := orderServicePkg.NewOrderService()
	_, err := orderService.FinalizePaidOrder(orderNo, orderServicePkg.FinalizePaidOrderOptions{
		PaymentMethodName:     paymentType,
		PaymentMethodID:       paymentConfigID,
		ExternalTransactionID: externalTransactionID,
		CallbackData:          callbackData,
		IPAddress:             utils.GetRealClientIP(c),
	})
	if err != nil {
		utils.LogError("PaymentNotify: failed to finalize paid order", err, map[string]interface{}{
			"order_no": orderNo,
		})
		utils.CreateBusinessLog(c, "payment_callback_process_failed", "支付回调处理失败（订单履约失败）", "error", map[string]interface{}{
			"order_no": orderNo, "payment_type": paymentType, "reason": err.Error(),
		})
		paymentCallbackAck(c, paymentType, false, "处理失败")
		return
	}

	utils.LogInfo("PaymentNotify: 订单状态已更新为paid - order_no=%s, order_id=%d, status=%s", orderNo, order.ID, order.Status)

	sendPaymentNotifications(db, orderNo)

	utils.CreateBusinessLog(c, "payment_callback_success", "支付回调处理成功（订单）", "info", map[string]interface{}{
		"order_no":     orderNo,
		"order_id":     order.ID,
		"payment_type": paymentType,
	})

	paymentCallbackAck(c, paymentType, true, "OK")
}

// PaymentNotify 统一的支付异步回调入口，按阶段拆分：参数解析 → 配置回退 → 验签分发 →
// 状态判定 → 订单/充值分流 → 金额校验 → 履约。
func PaymentNotify(c *gin.Context) {
	paymentType := c.Param("type")

	// 未认证回调端点：只记一条精简日志，避免攻击者刷请求造成日志洪水
	utils.LogInfo("PaymentNotify: 收到回调 payment_type=%s method=%s", paymentType, c.Request.Method)

	db := database.GetDB()

	// ===== Stripe / PayPal Webhook 特殊处理（JSON body + 签名头，非表单参数）=====
	if paymentType == "stripe" || paymentType == "paypal" {
		handleWebhookNotify(c, db, paymentType)
		return
	}

	// 解析回调参数与重复参数修正
	params := parseNotifyParams(c, paymentType)

	// 查找支付配置（codepay / yipay 协议同族，失败时互查兜底）
	paymentConfig, configOK := resolveNotifyPaymentConfig(c, db, paymentType)
	if !configOK {
		return
	}

	// 使用数据库中实际 pay_type 选择验签服务，而非 URL 路径中的 type 参数，
	// 避免因 notify_url 路径与 pay_type 不一致导致使用错误的签名算法。
	effectivePayType := paymentConfig.PayType
	utils.LogInfo("PaymentNotify: using effective pay_type=%s (url_type=%s)", effectivePayType, paymentType)

	// 验签分发（不支持的类型与验签失败都在这里回复）
	verified, verifiedOK := verifyNotifySign(c, paymentType, paymentConfig, effectivePayType, params)
	if !verifiedOK || !verified {
		return
	}

	// 解析订单号 / 外部交易号（并修正平台重复追加的参数）
	orderNo, externalTransactionID := resolveNotifyOrderNo(params)

	// 交易状态判定（未成功的回调按平台要求直接应答）
	if !checkNotifyTradeStatus(c, paymentType, orderNo, params) {
		return
	}

	// 验证码服务订单（独立表 service_orders）：按订单号命中则走服务订单履约
	var svcOrder models.ServiceOrder
	if err := db.Where("order_no = ?", orderNo).First(&svcOrder).Error; err == nil {
		applyServiceOrderPayment(c, db, &svcOrder, paymentType, orderNo, externalTransactionID, paymentConfig.ID, params)
		return
	}

	// 定位订单或充值记录
	order, isRecharge, orderOK := resolveNotifyOrder(c, db, paymentType, orderNo, externalTransactionID)
	if !orderOK {
		return
	}

	// 分流：充值入账 / 订单履约
	if isRecharge {
		applyRechargePayment(c, db, paymentType, orderNo, externalTransactionID, paymentConfig.ID, params)
		return
	}

	applyOrderPayment(c, db, order, paymentType, orderNo, externalTransactionID, paymentConfig.ID, params)
}

// handleWebhookNotify 处理 Stripe / PayPal 的 Webhook 回调（JSON body + 签名头）。
func handleWebhookNotify(c *gin.Context, db *gorm.DB, paymentType string) {
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		c.String(http.StatusBadRequest, "读取请求体失败")
		return
	}

	paymentConfig, err := utils.FindEnabledPaymentConfig(db, paymentType)
	if err != nil {
		utils.LogError("handleWebhookNotify: payment config not found", err, map[string]interface{}{
			"payment_type": paymentType,
		})
		c.String(http.StatusBadRequest, "支付配置不存在")
		return
	}

	var orderNo string
	var verified bool

	switch paymentType {
	case "stripe":
		service, err := payment.NewStripeService(&paymentConfig)
		if err != nil {
			utils.LogError("handleWebhookNotify: stripe service init failed", err, nil)
			c.String(http.StatusBadRequest, "Stripe 配置错误")
			return
		}
		event, err := service.VerifyWebhook(body, c.GetHeader("Stripe-Signature"))
		if err != nil {
			utils.LogError("handleWebhookNotify: stripe webhook verify failed", err, nil)
			c.String(http.StatusBadRequest, "签名验证失败")
			return
		}
		if event.IsPaid() {
			orderNo = event.ExtractOrderNo()
			verified = true
		} else {
			// 非支付事件（如 payment_intent.created），直接 ACK 不处理
			c.String(http.StatusOK, "OK")
			return
		}

	case "paypal":
		service, err := payment.NewPayPalService(&paymentConfig)
		if err != nil {
			utils.LogError("handleWebhookNotify: paypal service init failed", err, nil)
			c.String(http.StatusBadRequest, "PayPal 配置错误")
			return
		}
		headers := map[string]string{
			"PAYPAL-AUTH-ALGO":         c.GetHeader("PAYPAL-AUTH-ALGO"),
			"PAYPAL-CERT-URL":          c.GetHeader("PAYPAL-CERT-URL"),
			"PAYPAL-TRANSMISSION-ID":   c.GetHeader("PAYPAL-TRANSMISSION-ID"),
			"PAYPAL-TRANSMISSION-SIG":  c.GetHeader("PAYPAL-TRANSMISSION-SIG"),
			"PAYPAL-TRANSMISSION-TIME": c.GetHeader("PAYPAL-TRANSMISSION-TIME"),
		}
		ok, err := service.VerifyWebhook(body, headers)
		if err != nil || !ok {
			utils.LogError("handleWebhookNotify: paypal webhook verify failed", err, nil)
			c.String(http.StatusBadRequest, "签名验证失败")
			return
		}
		var payload payment.PayPalWebhookPayload
		if err := json.Unmarshal(body, &payload); err != nil {
			c.String(http.StatusBadRequest, "事件解析失败")
			return
		}
		if payload.IsPaid() {
			orderNo = payload.ExtractOrderNo()
			verified = true
		} else {
			c.String(http.StatusOK, "OK")
			return
		}
	}

	if !verified || orderNo == "" {
		c.String(http.StatusOK, "OK")
		return
	}

	// 复用统一订单完成逻辑
	orderService := orderServicePkg.NewOrderService()
	_, err = orderService.FinalizePaidOrder(orderNo, orderServicePkg.FinalizePaidOrderOptions{
		PaymentMethodName: paymentType,
		PaymentMethodID:   paymentConfig.ID,
		IPAddress:         utils.GetRealClientIP(c),
	})
	if err != nil {
		utils.LogError("handleWebhookNotify: failed to finalize paid order", err, map[string]interface{}{
			"order_no": orderNo, "payment_type": paymentType,
		})
		c.String(http.StatusBadRequest, "处理失败")
		return
	}

	utils.LogInfo("handleWebhookNotify: 订单已支付 - order_no=%s, payment_type=%s", orderNo, paymentType)
	sendPaymentNotifications(db, orderNo)
	paymentCallbackAck(c, paymentType, true, "OK")
}

func sendPaymentNotifications(db *gorm.DB, orderNo string) {
	var latestOrder models.Order
	if err := db.Preload("Package").Where("order_no = ?", orderNo).First(&latestOrder).Error; err != nil {
		utils.LogErrorMsg("sendPaymentNotifications: 查询订单失败: order_no=%s, error=%v", orderNo, err)
		return
	}

	var latestUser models.User
	if err := db.First(&latestUser, latestOrder.UserID).Error; err != nil {
		utils.LogErrorMsg("sendPaymentNotifications: 查询用户失败: order_no=%s, user_id=%d, error=%v", orderNo, latestOrder.UserID, err)
		return
	}

	paymentTime := utils.FormatBeijingTime(utils.GetBeijingTime())
	// 通知里的"支付金额"用订单成交额（折后价）：余额支付订单 final_amount 为 0，
	// 直接取会让用户收到"支付成功 ¥0.00"的通知
	paidAmount := latestOrder.PaidAmount()
	paymentMethod := "在线支付"
	if latestOrder.PaymentMethodName.Valid {
		paymentMethod = latestOrder.PaymentMethodName.String
	}
	packageName := "未知套餐"
	var upgradeData map[string]interface{}
	isDeviceUpgrade := false
	if latestOrder.Package.ID > 0 {
		packageName = latestOrder.Package.Name
	} else if latestOrder.ExtraData.Valid && latestOrder.ExtraData.String != "" {
		var extraData map[string]interface{}
		if err := json.Unmarshal([]byte(latestOrder.ExtraData.String), &extraData); err == nil {
			if orderType, ok := extraData["type"].(string); ok && orderType == "device_upgrade" {
				isDeviceUpgrade = true
				upgradeData = extraData
				oldLimit := 0
				newLimit := 0
				addDays := 0
				if v, ok := extraData["old_device_limit"].(float64); ok {
					oldLimit = int(v)
				}
				if v, ok := extraData["new_device_limit"].(float64); ok {
					newLimit = int(v)
				}
				if v, ok := extraData["additional_days"].(float64); ok {
					addDays = int(v)
				}
				if oldLimit > 0 && newLimit > 0 && addDays > 0 {
					packageName = fmt.Sprintf("设备升级 (%d→%d台, +%d天)", oldLimit, newLimit, addDays)
				} else if oldLimit > 0 && newLimit > 0 {
					packageName = fmt.Sprintf("设备升级 (%d→%d台)", oldLimit, newLimit)
				} else if addDays > 0 {
					packageName = fmt.Sprintf("时长升级 (+%d天)", addDays)
				} else {
					packageName = "设备/时长升级"
				}
			} else if orderType == "custom_package" {
				devices := 0
				months := 0
				if v, ok := extraData["devices"].(float64); ok {
					devices = int(v)
				}
				if v, ok := extraData["months"].(float64); ok {
					months = int(v)
				}
				packageName = fmt.Sprintf("自定义套餐 (%d设备/%d月)", devices, months)
			} else {
				packageName = "设备/时长升级"
			}
		} else {
			packageName = "设备/时长升级"
		}
	}

	if notification.ShouldSendCustomerNotificationToUser(&latestUser, "order_paid", notification.ChannelEmail) {
		emailService := email.NewEmailService()
		templateBuilder := email.NewEmailTemplateBuilder()

		var paymentSuccessContent string
		if isDeviceUpgrade && upgradeData != nil {
			oldLimit := 0
			newLimit := 0
			addDevices := 0
			addDays := 0
			oldExpire := ""
			newExpire := ""
			if v, ok := upgradeData["old_device_limit"].(float64); ok {
				oldLimit = int(v)
			}
			if v, ok := upgradeData["new_device_limit"].(float64); ok {
				newLimit = int(v)
			}
			if v, ok := upgradeData["additional_devices"].(float64); ok {
				addDevices = int(v)
			}
			if v, ok := upgradeData["additional_days"].(float64); ok {
				addDays = int(v)
			}
			if v, ok := upgradeData["old_expire_time"].(string); ok {
				oldExpire = v
			}
			if v, ok := upgradeData["new_expire_time"].(string); ok {
				newExpire = v
			}
			paymentSuccessContent = templateBuilder.GetDeviceUpgradePaymentSuccessTemplate(
				latestUser.Username, latestOrder.OrderNo, paidAmount, paymentMethod, paymentTime,
				oldLimit, newLimit, addDevices, addDays, oldExpire, newExpire,
			)
		} else {
			paymentSuccessContent = templateBuilder.GetPaymentSuccessTemplate(
				latestUser.Username,
				latestOrder.OrderNo,
				packageName,
				paidAmount,
				paymentMethod,
				paymentTime,
			)
		}
		if err := emailService.QueueEmail(latestUser.Email, "支付成功通知", paymentSuccessContent, "payment_success"); err != nil {
			utils.LogErrorMsg("sendPaymentNotifications: 发送付款成功邮件失败: order_no=%s, email=%s, error=%v", latestOrder.OrderNo, latestUser.Email, err)
		} else {
			utils.LogInfo("sendPaymentNotifications: 付款成功邮件已加入队列: order_no=%s, email=%s", latestOrder.OrderNo, latestUser.Email)
		}

		if latestOrder.PackageID > 0 {
			var subscriptionInfo models.Subscription
			if err := db.Where("user_id = ?", latestUser.ID).First(&subscriptionInfo).Error; err == nil {
				baseURL := templateBuilder.GetBaseURL()
				// 邮件里的订阅链接用订阅域名（subscription_domain）；未配置时回退到网站域名。
				if subBase := utils.SubscriptionBaseURL(nil, database.GetDB()); subBase != "" {
					baseURL = subBase
				}
				universalURL := fmt.Sprintf("%s/api/v1/subscriptions/universal/%s", baseURL, subscriptionInfo.SubscriptionURL)
				clashURL := fmt.Sprintf("%s/api/v1/subscriptions/clash/%s", baseURL, subscriptionInfo.SubscriptionURL)
				multi := map[string]string{
					"universal":    universalURL,
					"clash":        clashURL,
					"stash":        fmt.Sprintf("%s/api/v1/client/subscribe?token=%s&type=stash", baseURL, subscriptionInfo.SubscriptionURL),
					"surge":        fmt.Sprintf("%s/api/v1/client/subscribe?token=%s&type=surge", baseURL, subscriptionInfo.SubscriptionURL),
					"quantumultx":  fmt.Sprintf("%s/api/v1/client/subscribe?token=%s&type=quantumultx", baseURL, subscriptionInfo.SubscriptionURL),
					"loon":         fmt.Sprintf("%s/api/v1/client/subscribe?token=%s&type=loon", baseURL, subscriptionInfo.SubscriptionURL),
					"singbox":      fmt.Sprintf("%s/api/v1/client/subscribe?token=%s&type=singbox", baseURL, subscriptionInfo.SubscriptionURL),
					"shadowrocket": fmt.Sprintf("%s/api/v1/client/subscribe?token=%s&type=shadowrocket", baseURL, subscriptionInfo.SubscriptionURL),
				}

				expireTime := "未设置"
				remainingDays := 0
				if !subscriptionInfo.ExpireTime.IsZero() {
					expireTime = utils.FormatBeijingTime(subscriptionInfo.ExpireTime)
					remainingDays, _ = utils.RemainingDays(subscriptionInfo.ExpireTime, utils.GetBeijingTime())
				}

				content := templateBuilder.GetMultiSubscriptionTemplate(
					latestUser.Username,
					multi,
					expireTime,
					remainingDays,
					subscriptionInfo.DeviceLimit,
					subscriptionInfo.CurrentDevices,
				)
				if err := emailService.QueueEmail(latestUser.Email, "服务配置信息", content, "subscription"); err != nil {
					utils.LogErrorMsg("sendPaymentNotifications: 发送订阅配置邮件失败: order_no=%s, email=%s, error=%v", latestOrder.OrderNo, latestUser.Email, err)
				} else {
					utils.LogInfo("sendPaymentNotifications: 订阅配置邮件已加入队列: order_no=%s, email=%s", latestOrder.OrderNo, latestUser.Email)
				}
			} else {
				utils.LogErrorMsg("sendPaymentNotifications: 查询订阅信息失败: order_no=%s, user_id=%d, error=%v", latestOrder.OrderNo, latestUser.ID, err)
			}
		}
	} else {
		utils.LogInfo("sendPaymentNotifications: 客户通知已禁用，跳过发送: order_no=%s", latestOrder.OrderNo)
	}

	notificationService := notification.NewNotificationService()
	if notification.ShouldSendCustomerNotificationToUser(&latestUser, "order_paid", notification.ChannelSystem) {
		content := fmt.Sprintf("您的订单 %s 已支付成功，金额 ¥%.2f。", latestOrder.OrderNo, paidAmount)
		if err := notificationService.CreateUserSystemNotification(&latestUser, "order_paid", "支付成功", content); err != nil {
			utils.LogErrorMsg("sendPaymentNotifications: 创建站内支付通知失败: order_no=%s, error=%v", latestOrder.OrderNo, err)
		}
	}

	adminData := map[string]interface{}{
		"order_no":       latestOrder.OrderNo,
		"username":       latestUser.Username,
		"amount":         paidAmount,
		"package_name":   packageName,
		"payment_method": paymentMethod,
		"payment_time":   paymentTime,
	}
	if isDeviceUpgrade && upgradeData != nil {
		for _, key := range []string{"old_device_limit", "new_device_limit", "additional_devices", "additional_days", "old_expire_time", "new_expire_time"} {
			if v, ok := upgradeData[key]; ok {
				adminData[key] = v
			}
		}
	}
	if err := notificationService.SendAdminNotification("order_paid", adminData); err != nil {
		utils.LogErrorMsg("sendPaymentNotifications: 发送管理员通知失败: order_no=%s, error=%v", latestOrder.OrderNo, err)
	} else {
		utils.LogInfo("sendPaymentNotifications: 管理员通知已发送: order_no=%s", latestOrder.OrderNo)
	}
}

func GetPaymentStatus(c *gin.Context) {
	transactionID := c.Param("id")
	user, ok := middleware.GetCurrentUser(c)
	if !ok {
		utils.ErrorResponse(c, http.StatusUnauthorized, "未登录", nil)
		return
	}

	db := database.GetDB()
	var transaction models.PaymentTransaction
	if err := db.Where("id = ? AND user_id = ?", transactionID, user.ID).First(&transaction).Error; err != nil {
		utils.ErrorResponse(c, http.StatusNotFound, "支付交易不存在", err)
		return
	}

	if transaction.Status == "pending" && shouldQueryPaymentStatus(transaction.CreatedAt) {
		orderNo := ""
		isRecharge := false
		if transaction.OrderID > 0 {
			var order models.Order
			if err := db.Where("id = ? AND user_id = ?", transaction.OrderID, user.ID).First(&order).Error; err == nil {
				orderNo = order.OrderNo
			}
		} else if transaction.TransactionID.Valid && transaction.TransactionID.String != "" {
			orderNo = transaction.TransactionID.String
			isRecharge = true
		}
		if orderNo != "" {
			if success, err := performPaymentStatusQuery(db, orderNo, isRecharge); success {
				db.Where("id = ? AND user_id = ?", transactionID, user.ID).First(&transaction)
			} else if err != nil {
				utils.LogWarn("GetPaymentStatus: active payment query failed: %+v", map[string]interface{}{
					"transaction_id": transactionID,
					"order_no":       orderNo,
					"error":          err.Error(),
				})
			}
		}
	}

	utils.SuccessResponse(c, http.StatusOK, "", gin.H{
		"status":   transaction.Status,
		"amount":   transaction.Amount, // 单位已统一为元
		"order_id": transaction.OrderID,
	})
}
