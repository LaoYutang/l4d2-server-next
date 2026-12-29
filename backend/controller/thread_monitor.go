package controller

import (
	"errors"
	"l4d2-manager-next/logic"
	"l4d2-manager-next/middlewares"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

var (
	getThreadMonitor   = logic.GetThreadMonitor
	startThreadMonitor = logic.StartThreadMonitor
	stopThreadMonitor  = logic.StopThreadMonitor
)

func requireThreadMonitorAdmin(c *gin.Context) bool {
	c.Header("Cache-Control", "no-store")
	if c.GetString("role") != middlewares.RoleAdmin {
		FailWithError(c, http.StatusForbidden, "需要管理员权限")
		return false
	}
	return true
}

func GetThreadMonitorStatus(c *gin.Context) {
	if !requireThreadMonitorAdmin(c) {
		return
	}
	taskID, afterSeq, ok := parseThreadMonitorForm(c, false)
	if !ok {
		FailWithError(c, http.StatusBadRequest, "检测任务 ID 或数据序号无效")
		return
	}
	snapshot, err := getThreadMonitor(taskID, afterSeq)
	respondThreadMonitor(c, snapshot, err)
}

func StartThreadMonitor(c *gin.Context) {
	defer LogOp(c, "开始 10ms 主线程负荷检测")()
	if !requireThreadMonitorAdmin(c) {
		return
	}
	if c.Request.ContentLength != 0 || c.Request.URL.RawQuery != "" {
		FailWithError(c, http.StatusBadRequest, "开始检测接口不接收参数")
		return
	}
	snapshot, err := startThreadMonitor()
	respondThreadMonitor(c, snapshot, err)
}

func StopThreadMonitor(c *gin.Context) {
	defer LogOp(c, "停止 10ms 主线程负荷检测")()
	if !requireThreadMonitorAdmin(c) {
		return
	}
	taskID, _, ok := parseThreadMonitorForm(c, true)
	if !ok {
		FailWithError(c, http.StatusBadRequest, "请只提供有效的检测任务 ID")
		return
	}
	snapshot, err := stopThreadMonitor(taskID)
	respondThreadMonitor(c, snapshot, err)
}

// An empty status request recovers the current task. Stops and incremental
// reads must refer to a specific task so stale tabs cannot affect a new run.
func parseThreadMonitorForm(c *gin.Context, stop bool) (string, int, bool) {
	r := c.Request
	if r.URL.RawQuery != "" {
		return "", 0, false
	}
	if r.ContentLength == 0 {
		return "", 0, !stop
	}
	const maxBody = 4 << 10
	r.Body = http.MaxBytesReader(c.Writer, r.Body, maxBody)
	switch c.ContentType() {
	case "multipart/form-data":
		if r.ParseMultipartForm(maxBody) != nil || len(r.MultipartForm.File) != 0 {
			return "", 0, false
		}
	case "application/x-www-form-urlencoded":
		if r.ParseForm() != nil {
			return "", 0, false
		}
	default:
		return "", 0, false
	}
	for key, values := range r.PostForm {
		if len(values) != 1 || (key != "task_id" && (stop || key != "after_seq")) {
			return "", 0, false
		}
	}
	taskID := r.PostForm.Get("task_id")
	if stop || r.PostForm.Has("task_id") {
		id, err := uuid.Parse(taskID)
		if err != nil || id.String() != taskID || id.Version() != 4 || id.Variant() != uuid.RFC4122 {
			return "", 0, false
		}
	}
	if !r.PostForm.Has("after_seq") {
		return taskID, 0, true
	}
	seq, err := strconv.ParseUint(r.PostForm.Get("after_seq"), 10, 16)
	if err != nil || seq > 300 || (seq != 0 && taskID == "") {
		return "", 0, false
	}
	return taskID, int(seq), true
}

func respondThreadMonitor(c *gin.Context, snapshot logic.ThreadMonitorSnapshot, err error) {
	switch {
	case err == nil:
		c.JSON(http.StatusOK, snapshot)
	case errors.Is(err, logic.ErrThreadTaskNotFound):
		FailWithError(c, http.StatusNotFound, "检测任务不存在或已过期")
	case errors.Is(err, logic.ErrThreadMonitorUnavailable):
		FailWithError(c, http.StatusConflict, "%s", err.Error())
	default:
		FailWithError(c, http.StatusInternalServerError, "主线程负荷检测失败")
	}
}
