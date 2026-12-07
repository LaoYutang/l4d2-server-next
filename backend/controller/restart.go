package controller

import (
	"errors"
	"fmt"
	"l4d2-manager-next/logic"
	"net/http"
	"os"

	"github.com/gin-gonic/gin"
)

func Restart(c *gin.Context) {
	defer LogOp(c, "执行重启操作")()

	byRCON := os.Getenv("L4D2_RESTART_BY_RCON") == "true"
	restart := logic.RunServerRestartCommand
	if byRCON {
		restart = restartByRcon
	}

	if err := logic.WithServerPowerOperation(restart); err != nil {
		switch {
		case errors.Is(err, logic.ErrServerPowerBusy):
			FailWithError(c, http.StatusConflict, "已有服务器启停或重启操作正在执行")
		case byRCON:
			FailWithError(c, http.StatusInternalServerError, "%s", err.Error())
		default:
			FailWithError(c, http.StatusInternalServerError, "重启失败: %v", err)
		}
		return
	}

	if !byRCON {
		c.String(http.StatusOK, "重启成功，请等待服务器启动")
	}
}

func restartByRcon() error {
	conn, err := getRconConnection()
	if err != nil {
		return err
	}

	defer conn.Close()

	_, err = conn.Execute("_restart")
	if err != nil {
		return fmt.Errorf("RCON命令执行失败: %v", err)
	}

	return nil
}
