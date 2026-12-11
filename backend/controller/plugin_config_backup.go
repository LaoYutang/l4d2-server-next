package controller

import (
	"errors"
	"fmt"
	"l4d2-manager-next/logic"
	"l4d2-manager-next/middlewares"
	"net/http"

	"github.com/gin-gonic/gin"
)

type pluginConfigBackupID struct {
	ID string `json:"id" binding:"required"`
}

type pluginConfigBackupRestoreRequest struct {
	ID           string                             `json:"id" binding:"required"`
	Target       *logic.PluginConfigBackupTargetRef `json:"target" binding:"required"`
	PreviewToken string                             `json:"preview_token"`
}

func bindPluginConfigBackup(c *gin.Context, req any) bool {
	if c.GetString("role") != middlewares.RoleAdmin {
		FailWithError(c, http.StatusForbidden, "需要管理员权限")
		return false
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	if err := c.ShouldBindJSON(req); err != nil {
		FailWithError(c, http.StatusBadRequest, "插件配置备份请求无效")
		return false
	}
	return true
}

func failPluginConfigBackup(c *gin.Context, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, logic.ErrPluginConfigBackupNotFound):
		status = http.StatusNotFound
	case errors.Is(err, logic.ErrPluginConfigBackupConflict), errors.Is(err, logic.ErrPluginOperationBusy):
		status = http.StatusConflict
	case errors.Is(err, logic.ErrInvalidPluginConfigBackup):
		status = http.StatusBadRequest
	}
	FailWithError(c, status, "%v", err)
}

func ListPluginConfigBackupCandidates(c *gin.Context) {
	var req struct {
		PluginName string `json:"plugin_name" binding:"required"`
	}
	if !bindPluginConfigBackup(c, &req) {
		return
	}
	items, err := logic.ListPluginConfigBackupCandidates(req.PluginName)
	if err != nil {
		failPluginConfigBackup(c, err)
		return
	}
	c.JSON(http.StatusOK, items)
}

func ListPluginConfigBackups(c *gin.Context) {
	var req struct {
		PluginName string `json:"plugin_name"`
	}
	if !bindPluginConfigBackup(c, &req) {
		return
	}
	backups, err := logic.ListPluginConfigBackups(req.PluginName)
	if err != nil {
		failPluginConfigBackup(c, err)
		return
	}
	c.JSON(http.StatusOK, backups)
}

func CreatePluginConfigBackup(c *gin.Context) {
	var req struct {
		PluginName string                            `json:"plugin_name" binding:"required"`
		Note       string                            `json:"note"`
		Items      []logic.PluginConfigBackupItemKey `json:"items" binding:"required,min=1"`
	}
	if !bindPluginConfigBackup(c, &req) {
		return
	}
	defer LogOp(c, fmt.Sprintf("备份插件配置 %s，%d 项", req.PluginName, len(req.Items)))()
	backup, err := logic.CreatePluginConfigBackup(req.PluginName, req.Note, req.Items)
	if err != nil {
		failPluginConfigBackup(c, err)
		return
	}
	c.JSON(http.StatusOK, backup)
}

func GetPluginConfigBackup(c *gin.Context) {
	var req pluginConfigBackupID
	if !bindPluginConfigBackup(c, &req) {
		return
	}
	backup, err := logic.GetPluginConfigBackup(req.ID)
	if err != nil {
		failPluginConfigBackup(c, err)
		return
	}
	c.JSON(http.StatusOK, backup)
}

func PreviewPluginConfigBackup(c *gin.Context) {
	var req pluginConfigBackupRestoreRequest
	if !bindPluginConfigBackup(c, &req) {
		return
	}
	preview, err := logic.PreviewPluginConfigBackup(req.ID, *req.Target)
	if err != nil {
		failPluginConfigBackup(c, err)
		return
	}
	c.JSON(http.StatusOK, preview)
}

func ApplyPluginConfigBackup(c *gin.Context) {
	var req pluginConfigBackupRestoreRequest
	if !bindPluginConfigBackup(c, &req) {
		return
	}
	defer LogOp(c, fmt.Sprintf("应用插件配置备份 %s 到 %s", req.ID, req.Target.PluginName))()
	applied, err := logic.ApplyPluginConfigBackup(req.ID, *req.Target, req.PreviewToken)
	if err != nil {
		failPluginConfigBackup(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"applied": applied})
}

func ListPluginConfigBackupTargets(c *gin.Context) {
	var req pluginConfigBackupID
	if !bindPluginConfigBackup(c, &req) {
		return
	}
	targets, err := logic.ListPluginConfigBackupTargets(req.ID)
	if err != nil {
		failPluginConfigBackup(c, err)
		return
	}
	c.JSON(http.StatusOK, targets)
}

func DeletePluginConfigBackup(c *gin.Context) {
	var req pluginConfigBackupID
	if !bindPluginConfigBackup(c, &req) {
		return
	}
	defer LogOp(c, "删除插件配置备份 "+req.ID)()
	if err := logic.DeletePluginConfigBackup(req.ID); err != nil {
		failPluginConfigBackup(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{})
}
