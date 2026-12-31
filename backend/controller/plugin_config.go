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

func pluginConfigAccess(c *gin.Context) logic.PluginConfigAccess {
	switch c.GetString("role") {
	case middlewares.RoleAdmin:
		return logic.PluginConfigManage
	case middlewares.RoleGuest:
		return logic.PluginConfigTemporary
	default:
		return logic.PluginConfigNone
	}
}

func ExecPluginConfig(c *gin.Context) {
	if c.GetString("role") != middlewares.RoleAdmin {
		FailWithError(c, http.StatusForbidden, "需要管理员权限")
		return
	}
	var req struct {
		PluginName       string `json:"plugin_name" binding:"required"`
		ConfigName       string `json:"config_name" binding:"required"`
		ExpectedRevision string `json:"expected_revision" binding:"required"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8<<10)
	if err := c.ShouldBindJSON(&req); err != nil {
		FailWithError(c, http.StatusBadRequest, "无效的插件配置执行请求")
		return
	}
	defer LogOp(c, "临时执行插件配置 "+strconv.Quote(req.PluginName)+" "+strconv.Quote(req.ConfigName))()

	output, err := execPluginConfig(req.PluginName, req.ConfigName, req.ExpectedRevision)
	if err != nil {
		switch {
		case errors.Is(err, logic.ErrInvalidPluginConfigExec):
			FailWithError(c, http.StatusBadRequest, "%v", logic.ErrInvalidPluginConfigExec)
		case errors.Is(err, logic.ErrPluginConfigConflict):
			failPluginConfig(c, err)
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
	access := pluginConfigAccess(c)
	if access == logic.PluginConfigNone {
		FailWithError(c, http.StatusForbidden, "没有插件配置权限")
		return
	}
	pluginName := c.PostForm("name")
	if pluginName == "" {
		FailWithError(c, http.StatusBadRequest, "插件名称不能为空")
		return
	}

	configs, err := access.KeyValues(pluginName, c.PostForm("path"))
	if err != nil {
		failPluginConfig(c, err)
		return
	}

	c.JSON(http.StatusOK, configs)
}

type UpdateConfigRequest struct {
	Name             string             `json:"name" binding:"required"`
	Path             string             `json:"path" binding:"required"`
	ExpectedRevision string             `json:"expected_revision" binding:"required"`
	Updates          map[string]*string `json:"updates" binding:"required"`
}

func UpdatePluginConfig(c *gin.Context) {
	role, _ := c.Get("role")
	if role != "admin" {
		FailWithError(c, http.StatusForbidden, "需要管理员权限")
		return
	}

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4*logic.MaxPluginTextConfigBytes)
	var req UpdateConfigRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		FailWithError(c, http.StatusBadRequest, "无效的请求格式")
		return
	}
	updates := make(map[string]string, len(req.Updates))
	for key, value := range req.Updates {
		if value == nil {
			FailWithError(c, http.StatusBadRequest, "配置值必须是字符串")
			return
		}
		updates[key] = *value
	}
	defer LogOp(c, formatPluginConfigAuditDetail(req.Name+" / "+req.Path, updates))()

	file, err := logic.SavePluginConfig(req.Name, req.Path, req.ExpectedRevision, updates)
	if err != nil {
		failPluginConfig(c, err)
		return
	}

	c.JSON(http.StatusOK, file)
}

func formatPluginConfigAuditDetail(configName string, updates map[string]string) string {
	keys := make([]string, 0, len(updates))
	for key := range updates {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	return "更新插件配置: " + configName + "，修改项: " + strings.Join(keys, ", ")
}
