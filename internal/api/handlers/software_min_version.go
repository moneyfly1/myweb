package handlers

import (
	"net/http"

	"cboard-go/internal/core/database"
	"cboard-go/internal/models"
	"cboard-go/internal/utils"

	"github.com/gin-gonic/gin"
)

// GetSoftwareMinVersion GET /api/v1/software/min-version
// MoneyFly 等自研客户端启动时会请求该接口做版本检查；此前没有这个路由，
// 返回 404 会让客户端提示「请求未知」。这里按 software 配置返回版本信息。
func GetSoftwareMinVersion(c *gin.Context) {
	db := database.GetDB()
	var configs []models.SystemConfig
	db.Where("category = ?", "software").Find(&configs)
	cfg := make(map[string]string, len(configs))
	for _, v := range configs {
		cfg[v.Key] = v.Value
	}

	latest := cfg["moneyfly_version"]
	if latest == "" {
		latest = "2.2.42"
	}
	minVersion := cfg["moneyfly_min_version"]
	if minVersion == "" {
		minVersion = "2.2.0"
	}
	enabled := cfg["moneyfly_enabled"] != "false" && cfg["moneyfly_enabled"] != "0"

	// 按平台返回下载地址（客户端传 platform=android/windows/macos/ios）
	downloadURL := ""
	switch c.Query("platform") {
	case "android":
		downloadURL = cfg["moneyfly_android_url"]
	case "windows":
		downloadURL = cfg["moneyfly_windows_url"]
	case "macos":
		downloadURL = cfg["moneyfly_macos_url"]
	case "ios":
		downloadURL = cfg["moneyfly_ios_url"]
	}

	utils.SuccessResponse(c, http.StatusOK, "", gin.H{
		"min_version":    minVersion,
		"latest_version": latest,
		"force_update":   false,
		"enabled":        enabled,
		"download_url":   downloadURL,
	})
}
