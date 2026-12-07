package controller

import (
	"context"
	"errors"
	"l4d2-manager-next/logic"
	"l4d2-manager-next/middlewares"
	"net/http"

	"github.com/gin-gonic/gin"
)

func requireServerPowerAdmin(c *gin.Context) bool {
	if c.GetString("role") == middlewares.RoleAdmin {
		return true
	}
	FailWithError(c, http.StatusForbidden, "需要管理员权限")
	return false
}

func GetServerPowerCapabilities(c *gin.Context) {
	if !requireServerPowerAdmin(c) {
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"supported": logic.ServerPowerSupported(c.Request.Context())})
}

func StartServer(c *gin.Context) {
	changeServerPower(c, "启动", logic.StartServer)
}

func StopServer(c *gin.Context) {
	changeServerPower(c, "停止", logic.StopServer)
}

func changeServerPower(c *gin.Context, action string, run func(context.Context) error) {
	defer LogOp(c, "执行"+action+"服务器操作")()
	if !requireServerPowerAdmin(c) {
		return
	}
	if c.Request.ContentLength != 0 || c.Request.URL.RawQuery != "" {
		FailWithError(c, http.StatusBadRequest, "服务器启停接口不接收参数")
		return
	}

	err := run(c.Request.Context())
	switch {
	case err == nil:
		c.String(http.StatusOK, "%s指令已发送", action)
	case errors.Is(err, logic.ErrServerPowerBusy):
		FailWithError(c, http.StatusConflict, "已有服务器启停或重启操作正在执行")
	case errors.Is(err, logic.ErrServerPowerUnsupported):
		FailWithError(c, http.StatusConflict, "当前部署不支持面板启停")
	case errors.Is(err, logic.ErrServerPowerTimeout):
		FailWithError(c, http.StatusGatewayTimeout, "%s命令执行超时，请核实服务器状态", action)
	default:
		FailWithError(c, http.StatusInternalServerError, "%s命令执行失败，请检查服务管理配置", action)
	}
}
