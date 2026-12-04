package controller

import (
	"l4d2-manager-next/consts"
	"l4d2-manager-next/logic"
	"net/http"

	"github.com/gin-gonic/gin"
)

func GetVersion(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"version": consts.Version})
}

func GetPanelVersionUpdate(c *gin.Context) {
	update, err := logic.CheckPanelRelease(c.Request.Context(), consts.Version)
	if err != nil {
		FailWithError(c, http.StatusBadGateway, "暂时无法查询 GitHub 正式版本")
		return
	}
	c.JSON(http.StatusOK, gin.H{"update": update})
}
