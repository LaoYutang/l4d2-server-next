package controller

import (
	"errors"
	"l4d2-manager-next/logic"
	"l4d2-manager-next/middlewares"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

var execPluginConfig = logic.ExecPluginConfig

func ExecPluginConfig(c *gin.Context) {
	if c.GetString("role") != middlewares.RoleAdmin {
		FailWithError(c, http.StatusForbidden, "需要管理员权限")
		return
	}
	var req struct {
		PluginName string `json:"plugin_name" binding:"required"`
		ConfigName string `json:"config_name" binding:"required"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8<<10)
	if err := c.ShouldBindJSON(&req); err != nil {
		FailWithError(c, http.StatusBadRequest, "无效的插件配置执行请求")
		return
	}
	defer LogOp(c, "临时执行插件配置 "+strconv.Quote(req.PluginName)+" "+strconv.Quote(req.ConfigName))()

	output, err := execPluginConfig(req.PluginName, req.ConfigName)
	if err != nil {
		switch {
		case errors.Is(err, logic.ErrInvalidPluginConfigExec):
			FailWithError(c, http.StatusBadRequest, "%v", logic.ErrInvalidPluginConfigExec)
		case errors.Is(err, logic.ErrPluginConfigExecUnavailable):
			FailWithError(c, http.StatusNotFound, "%v", logic.ErrPluginConfigExecUnavailable)
		case errors.Is(err, logic.ErrPluginOperationBusy):
			FailWithError(c, http.StatusConflict, "%v", logic.ErrPluginOperationBusy)
		case errors.Is(err, logic.ErrPluginConfigExecRCON):
			FailWithError(c, http.StatusBadGateway, "%v", logic.ErrPluginConfigExecRCON)
		case errors.Is(err, logic.ErrPluginConfigExecRefused):
			FailWithError(c, http.StatusBadGateway, "%v", logic.ErrPluginConfigExecRefused)
		default:
			FailWithError(c, http.StatusInternalServerError, "无法验证游戏服务器的插件配置")
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"output": output})
}

func GetPluginConfig(c *gin.Context) {
	pluginName := c.PostForm("name")
	if pluginName == "" {
		FailWithError(c, http.StatusBadRequest, "插件名称不能为空")
		return
	}

	configs, err := logic.GetPluginConfigs(pluginName)
	if err != nil {
		FailWithError(c, http.StatusInternalServerError, "获取插件配置失败: %v", err)
		return
	}

	c.JSON(http.StatusOK, configs)
}

type UpdateConfigRequest struct {
	ConfigName string            `json:"config_name"`
	Updates    map[string]string `json:"updates"`
}

func UpdatePluginConfig(c *gin.Context) {
	role, _ := c.Get("role")
	if role != "admin" {
		FailWithError(c, http.StatusForbidden, "需要管理员权限")
		return
	}

	var req UpdateConfigRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		FailWithError(c, http.StatusBadRequest, "无效的请求格式")
		return
	}
	defer LogOp(c, formatPluginConfigAuditDetail(req.ConfigName, req.Updates))()

	if err := logic.SavePluginConfig(req.ConfigName, req.Updates); err != nil {
		FailWithError(c, http.StatusInternalServerError, "保存配置失败: %v", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "success"})
}

func formatPluginConfigAuditDetail(configName string, updates map[string]string) string {
	keys := make([]string, 0, len(updates))
	for key := range updates {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	changes := make([]string, 0, len(keys))
	for _, key := range keys {
		changes = append(changes, key+"="+strconv.Quote(updates[key]))
	}
	if len(changes) == 0 {
		return "更新插件配置: " + configName + "，修改项: 无"
	}
	return "更新插件配置: " + configName + "，修改项: " + strings.Join(changes, ", ")
}
