package controller

import (
	"errors"
	"fmt"
	"l4d2-manager-next/logic"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

var (
	enableAndLoadPlugin = logic.EnableAndLoadPlugin
	loadPlugin          = logic.LoadPlugin
)

func GetPlugins(c *gin.Context) {
	access := pluginConfigAccess(c)
	if access == logic.PluginConfigNone {
		FailWithError(c, http.StatusForbidden, "没有插件配置权限")
		return
	}
	plugins, err := logic.GetPluginsForConfigAccess(access)
	if err != nil {
		FailWithError(c, http.StatusInternalServerError, "获取插件列表失败: %v", err)
		return
	}
	c.JSON(http.StatusOK, plugins)
}

func UploadPlugin(c *gin.Context) {
	role, _ := c.Get("role")
	if role != "admin" {
		FailWithError(c, http.StatusForbidden, "需要管理员权限")
		return
	}

	// Bound the whole multipart body before Gin can buffer files in memory or on disk.
	const bodyLimit = logic.MaxPluginUploadBytes + (1 << 20)
	if c.Request.ContentLength > bodyLimit {
		FailWithError(c, http.StatusRequestEntityTooLarge, "单次插件上传不能超过 512 MiB")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, bodyLimit)
	form, err := c.MultipartForm()
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			FailWithError(c, http.StatusRequestEntityTooLarge, "单次插件上传不能超过 512 MiB")
		} else {
			FailWithError(c, http.StatusBadRequest, "解析表单失败: %v", err)
		}
		return
	}
	defer form.RemoveAll()

	files := form.File["file"]
	if len(files) == 0 {
		FailWithError(c, http.StatusBadRequest, "未上传文件")
		return
	}

	var filenames []string
	var total int64
	for _, header := range files {
		total += header.Size
		if total > logic.MaxPluginUploadBytes {
			FailWithError(c, http.StatusRequestEntityTooLarge, "单次插件上传不能超过 512 MiB")
			return
		}
		filenames = append(filenames, header.Filename)
	}
	defer LogOp(c, "上传插件: "+strings.Join(filenames, ", "))()

	var errs []string
	for _, header := range files {
		if c.Request.Context().Err() != nil {
			errs = append(errs, "上传已取消，剩余插件包未处理")
			break
		}
		file, err := header.Open()
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s 打开失败: %v", header.Filename, err))
			continue
		}

		if err := logic.UploadPluginContext(c.Request.Context(), file, header.Size, header.Filename); err != nil {
			errs = append(errs, fmt.Sprintf("%s 上传失败: %v", header.Filename, err))
		}
		file.Close()
	}

	if len(errs) > 0 {
		FailWithError(c, http.StatusInternalServerError, "%s", strings.Join(errs, "; "))
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "插件上传成功"})
}

type PluginExportTaskRequest struct {
	TaskID string `json:"task_id"`
}

func StartExportAllPlugins(c *gin.Context) {
	role, _ := c.Get("role")
	if role != "admin" {
		FailWithError(c, http.StatusForbidden, "需要管理员权限")
		return
	}

	defer LogOp(c, "导出所有插件")()

	progress, err := logic.StartPluginExportTask()
	if err != nil {
		FailWithError(c, http.StatusInternalServerError, "启动插件导出失败: %v", err)
		return
	}

	c.JSON(http.StatusOK, progress)
}

func GetExportAllPluginsStatus(c *gin.Context) {
	role, _ := c.Get("role")
	if role != "admin" {
		FailWithError(c, http.StatusForbidden, "需要管理员权限")
		return
	}

	var req PluginExportTaskRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		FailWithError(c, http.StatusBadRequest, "参数错误: %v", err)
		return
	}
	if req.TaskID == "" {
		FailWithError(c, http.StatusBadRequest, "导出任务ID不能为空")
		return
	}

	progress, err := logic.GetPluginExportProgress(req.TaskID)
	if err != nil {
		FailWithError(c, http.StatusNotFound, "获取导出进度失败: %v", err)
		return
	}

	c.JSON(http.StatusOK, progress)
}

func DownloadExportAllPlugins(c *gin.Context) {
	role, _ := c.Get("role")
	if role != "admin" {
		FailWithError(c, http.StatusForbidden, "需要管理员权限")
		return
	}

	var req PluginExportTaskRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		FailWithError(c, http.StatusBadRequest, "参数错误: %v", err)
		return
	}
	if req.TaskID == "" {
		FailWithError(c, http.StatusBadRequest, "导出任务ID不能为空")
		return
	}

	zipPath, err := logic.GetCompletedPluginExportPath(req.TaskID)
	if err != nil {
		FailWithError(c, http.StatusBadRequest, "下载导出文件失败: %v", err)
		return
	}
	defer logic.CleanupPluginExportTask(req.TaskID)

	c.FileAttachment(zipPath, logic.PluginExportFileName)
}

func CancelExportAllPlugins(c *gin.Context) {
	role, _ := c.Get("role")
	if role != "admin" {
		FailWithError(c, http.StatusForbidden, "需要管理员权限")
		return
	}

	var req PluginExportTaskRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		FailWithError(c, http.StatusBadRequest, "参数错误: %v", err)
		return
	}
	if req.TaskID == "" {
		FailWithError(c, http.StatusBadRequest, "导出任务ID不能为空")
		return
	}

	defer LogOp(c, "取消插件导出: "+req.TaskID)()

	progress, err := logic.CancelPluginExportTask(req.TaskID)
	if err != nil {
		FailWithError(c, http.StatusNotFound, "取消导出失败: %v", err)
		return
	}

	c.JSON(http.StatusOK, progress)
}

type GetStorePluginsRequest struct {
	ForceRefresh bool   `json:"force_refresh"`
	ProxyUrl     string `json:"proxy_url"`
	Repo         string `json:"repo"`
}

func GetStorePlugins(c *gin.Context) {
	var req GetStorePluginsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		// allow empty body
	}

	plugins, err := logic.FetchStorePlugins(c.Request.Context(), req.ForceRefresh, req.ProxyUrl, req.Repo)
	if err != nil {
		FailWithError(c, http.StatusInternalServerError, "获取插件商店列表失败: %v", err)
		return
	}
	c.JSON(http.StatusOK, plugins)
}

type DownloadPluginRequest struct {
	Name     string `json:"name"`
	ProxyUrl string `json:"proxy_url"`
	Repo     string `json:"repo"`
}

func DownloadStorePlugin(c *gin.Context) {
	role, _ := c.Get("role")
	if role != "admin" {
		FailWithError(c, http.StatusForbidden, "需要管理员权限")
		return
	}

	var req DownloadPluginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		FailWithError(c, http.StatusBadRequest, "参数错误: %v", err)
		return
	}

	if req.Name == "" {
		FailWithError(c, http.StatusBadRequest, "插件名称不能为空")
		return
	}

	defer LogOp(c, "从商店下载插件: "+req.Name)()

	progress, err := logic.StartStorePluginDownload(c.Request.Context(), req.Name, req.ProxyUrl, req.Repo)
	if err != nil {
		FailWithError(c, http.StatusInternalServerError, "下载插件失败: %v", err)
		return
	}

	c.JSON(http.StatusOK, progress)
}

type StoreDownloadStatusRequest struct {
	Repo string `json:"repo"`
}

func GetStoreDownloadStatus(c *gin.Context) {
	var req StoreDownloadStatusRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		// allow empty body
	}

	c.JSON(http.StatusOK, logic.ListStorePluginDownloadProgress(req.Repo))
}

func CancelStoreDownload(c *gin.Context) {
	role, _ := c.Get("role")
	if role != "admin" {
		FailWithError(c, http.StatusForbidden, "需要管理员权限")
		return
	}

	var req DownloadPluginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		FailWithError(c, http.StatusBadRequest, "参数错误: %v", err)
		return
	}

	if req.Name == "" {
		FailWithError(c, http.StatusBadRequest, "插件名称不能为空")
		return
	}

	defer LogOp(c, "取消商店插件下载: "+req.Name)()

	progress, err := logic.CancelStorePluginDownload(req.Name, req.Repo)
	if err != nil {
		FailWithError(c, http.StatusInternalServerError, "取消下载失败: %v", err)
		return
	}

	c.JSON(http.StatusOK, progress)
}

func EnablePlugin(c *gin.Context) {
	role, _ := c.Get("role")
	if role != "admin" {
		FailWithError(c, http.StatusForbidden, "需要管理员权限")
		return
	}

	name := c.PostForm("name")
	if name == "" {
		FailWithError(c, http.StatusBadRequest, "插件名称不能为空")
		return
	}
	defer LogOp(c, "启用插件: "+name)()

	if err := logic.EnablePlugin(name); err != nil {
		FailWithError(c, http.StatusInternalServerError, "启用插件失败: %v", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "插件启用成功"})
}

func EnableAndLoadPlugin(c *gin.Context) {
	role, _ := c.Get("role")
	if role != "admin" {
		FailWithError(c, http.StatusForbidden, "需要管理员权限")
		return
	}

	name := c.PostForm("name")
	if name == "" {
		FailWithError(c, http.StatusBadRequest, "插件名称不能为空")
		return
	}
	defer LogOp(c, "启用并立即加载插件: "+name)()

	if err := enableAndLoadPlugin(name); err != nil {
		writePluginLoadError(c, err, "启用并加载插件失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "插件启用并加载成功"})
}

func LoadPlugin(c *gin.Context) {
	role, _ := c.Get("role")
	if role != "admin" {
		FailWithError(c, http.StatusForbidden, "需要管理员权限")
		return
	}

	name := c.PostForm("name")
	if name == "" {
		FailWithError(c, http.StatusBadRequest, "插件名称不能为空")
		return
	}
	defer LogOp(c, "立即加载插件: "+name)()

	if err := loadPlugin(name); err != nil {
		writePluginLoadError(c, err, "立即加载插件失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "插件立即加载成功"})
}

func writePluginLoadError(c *gin.Context, err error, failureMessage string) {
	status, code, message := 0, "", ""
	switch {
	case errors.Is(err, logic.ErrPluginResultUnknown):
		status = http.StatusBadGateway
		code = "plugin_result_unknown"
		message = fmt.Sprintf("插件加载结果未确认，请检查服务器运行状态后再操作。详情: %v", err)
	case errors.Is(err, logic.ErrPluginOperationBusy):
		status = http.StatusConflict
		code = "plugin_operation_busy"
		message = "插件操作正在进行，请稍后重试"
	default:
		FailWithError(c, http.StatusInternalServerError, "%s: %v", failureMessage, err)
		return
	}
	LogError(c, message)
	c.JSON(status, gin.H{"error": code, "message": message})
}

func ReloadPlugin(c *gin.Context) {
	role, _ := c.Get("role")
	if role != "admin" {
		FailWithError(c, http.StatusForbidden, "需要管理员权限")
		return
	}

	name := c.PostForm("name")
	if name == "" {
		FailWithError(c, http.StatusBadRequest, "插件名称不能为空")
		return
	}
	defer LogOp(c, "立即重载插件: "+name)()

	if err := logic.ReloadPlugin(name); err != nil {
		FailWithError(c, http.StatusInternalServerError, "立即重载插件失败: %v", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "插件立即重载成功"})
}

func UnloadPlugin(c *gin.Context) {
	role, _ := c.Get("role")
	if role != "admin" {
		FailWithError(c, http.StatusForbidden, "需要管理员权限")
		return
	}

	name := c.PostForm("name")
	if name == "" {
		FailWithError(c, http.StatusBadRequest, "插件名称不能为空")
		return
	}
	defer LogOp(c, "立即卸载插件: "+name)()

	if err := logic.UnloadPlugin(name); err != nil {
		FailWithError(c, http.StatusInternalServerError, "立即卸载插件失败: %v", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "插件立即卸载成功"})
}

func DisablePlugin(c *gin.Context) {
	role, _ := c.Get("role")
	if role != "admin" {
		FailWithError(c, http.StatusForbidden, "需要管理员权限")
		return
	}

	name := c.PostForm("name")
	if name == "" {
		FailWithError(c, http.StatusBadRequest, "插件名称不能为空")
		return
	}
	defer LogOp(c, "禁用插件: "+name)()

	if err := logic.DisablePlugin(name); err != nil {
		FailWithError(c, http.StatusInternalServerError, "禁用插件失败: %v", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "插件禁用成功"})
}

func DisableAndUnloadPlugin(c *gin.Context) {
	role, _ := c.Get("role")
	if role != "admin" {
		FailWithError(c, http.StatusForbidden, "需要管理员权限")
		return
	}

	name := c.PostForm("name")
	if name == "" {
		FailWithError(c, http.StatusBadRequest, "插件名称不能为空")
		return
	}
	defer LogOp(c, "禁用并立即卸载插件: "+name)()

	if err := logic.DisableAndUnloadPlugin(name); err != nil {
		FailWithError(c, http.StatusInternalServerError, "禁用并卸载插件失败: %v", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "插件禁用并卸载成功"})
}

func DeletePlugin(c *gin.Context) {
	role, _ := c.Get("role")
	if role != "admin" {
		FailWithError(c, http.StatusForbidden, "需要管理员权限")
		return
	}

	name := c.PostForm("name")
	if name == "" {
		FailWithError(c, http.StatusBadRequest, "插件名称不能为空")
		return
	}
	defer LogOp(c, "删除插件: "+name)()

	if err := logic.DeletePlugin(name); err != nil {
		FailWithError(c, http.StatusInternalServerError, "删除插件失败: %v", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "插件删除成功"})
}

type BatchPluginRequest struct {
	Names []string `json:"names"`
}

func EnablePlugins(c *gin.Context) {
	role, _ := c.Get("role")
	if role != "admin" {
		FailWithError(c, http.StatusForbidden, "需要管理员权限")
		return
	}

	var req BatchPluginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		FailWithError(c, http.StatusBadRequest, "无效的请求格式")
		return
	}
	defer LogOp(c, "批量启用插件: "+strings.Join(req.Names, ", "))()

	if len(req.Names) == 0 {
		FailWithError(c, http.StatusBadRequest, "插件列表不能为空")
		return
	}

	if err := logic.EnablePlugins(req.Names); err != nil {
		FailWithError(c, http.StatusInternalServerError, "批量启用插件失败: %v", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "批量启用成功"})
}

func DisablePlugins(c *gin.Context) {
	role, _ := c.Get("role")
	if role != "admin" {
		FailWithError(c, http.StatusForbidden, "需要管理员权限")
		return
	}

	var req BatchPluginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		FailWithError(c, http.StatusBadRequest, "无效的请求格式")
		return
	}
	defer LogOp(c, "批量禁用插件: "+strings.Join(req.Names, ", "))()

	if len(req.Names) == 0 {
		FailWithError(c, http.StatusBadRequest, "插件列表不能为空")
		return
	}

	if err := logic.DisablePlugins(req.Names); err != nil {
		FailWithError(c, http.StatusInternalServerError, "批量禁用插件失败: %v", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "批量禁用成功"})
}

func GetPresets(c *gin.Context) {
	presets, err := logic.GetPresets()
	if err != nil {
		FailWithError(c, http.StatusInternalServerError, "获取预设列表失败: %v", err)
		return
	}
	c.JSON(http.StatusOK, presets)
}

func ApplyPreset(c *gin.Context) {
	role, _ := c.Get("role")
	if role != "admin" {
		FailWithError(c, http.StatusForbidden, "需要管理员权限")
		return
	}

	name := c.PostForm("name")
	if name == "" {
		FailWithError(c, http.StatusBadRequest, "预设名称不能为空")
		return
	}
	defer LogOp(c, "应用插件预设: "+name)()

	if err := logic.ApplyPreset(name); err != nil {
		FailWithError(c, http.StatusInternalServerError, "%v", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "预设应用成功"})
}

type GetPluginReadmeRequest struct {
	Name      string `json:"name"`
	FromStore bool   `json:"from_store"`
	ProxyUrl  string `json:"proxy_url"`
	Repo      string `json:"repo"`
}

func GetPluginReadme(c *gin.Context) {
	var req GetPluginReadmeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		FailWithError(c, http.StatusBadRequest, "参数错误: %v", err)
		return
	}

	if req.Name == "" {
		FailWithError(c, http.StatusBadRequest, "插件名称不能为空")
		return
	}

	if req.FromStore {
		content, fileName, err := logic.FetchStorePluginReadme(c.Request.Context(), req.Name, req.ProxyUrl, req.Repo)
		if err != nil {
			FailWithError(c, http.StatusBadGateway, "获取商店说明失败: %v", err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"content": content, "file_name": fileName})
		return
	}
	content, fileName, err := logic.GetPluginReadme(req.Name)
	if err != nil {
		content, fileName = "", ""
	}
	c.JSON(http.StatusOK, gin.H{"content": content, "file_name": fileName})
}
