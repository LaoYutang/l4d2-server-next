package controller

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"l4d2-manager-next/logic"
	"l4d2-manager-next/middlewares"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/axgle/mahonia"
	"github.com/gin-gonic/gin"
)

type LogListResponse struct {
	Installed  bool                                `json:"installed"`
	Message    string                              `json:"message,omitempty"`
	Categories map[string][]logic.SourceModLogFile `json:"categories,omitempty"`
	Console    *consoleLogInfo                     `json:"console,omitempty"`
}

type consoleLogInfo struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type sourceModLogDeleteRequest struct {
	Files []logic.SourceModLogDeleteTarget `json:"files"`
}

func decodeLogLine(line []byte) string {
	line = bytes.TrimRight(line, "\r")
	if utf8.Valid(line) {
		return string(line)
	}
	decoder := mahonia.NewDecoder("gbk")
	return decoder.ConvertString(string(line))
}

func sendSSELine(c *gin.Context, line string, flusher http.Flusher) {
	data, _ := json.Marshal(map[string]string{"line": line})
	fmt.Fprintf(c.Writer, "data: %s\n\n", string(data))
	flusher.Flush()
}

func ListSourceModLogs(c *gin.Context) {
	scan, err := logic.ScanSourceModLogs(time.Now())
	if err != nil {
		FailWithError(c, http.StatusInternalServerError, "读取日志目录失败: %v", err)
		return
	}
	result := LogListResponse{Installed: scan.Installed}
	if c.GetString("role") == middlewares.RoleAdmin {
		if file, err := logic.OpenConsoleLog(c.Request.Context()); err == nil {
			defer file.Close()
			if info, err := file.Stat(); err == nil {
				result.Console = &consoleLogInfo{Name: "console.log", Size: info.Size()}
			}
		}
	}
	if !scan.Installed {
		result.Message = "请安装 SourceMod"
		c.JSON(http.StatusOK, result)
		return
	}

	categories := map[string][]logic.SourceModLogFile{
		"L":      {},
		"errors": {},
		"other":  {},
	}
	for _, file := range scan.Files {
		categories[file.Category] = append(categories[file.Category], file)
	}

	result.Categories = categories
	c.JSON(http.StatusOK, result)
}

func ClearConsoleLog(c *gin.Context) {
	defer LogOp(c, "清空游戏控制台日志 console.log")()
	if !requireLogAdmin(c) {
		return
	}
	if c.Request.ContentLength != 0 || c.Request.URL.RawQuery != "" {
		c.String(http.StatusBadRequest, "清空控制台日志不接收参数")
		return
	}
	if err := logic.ClearConsoleLog(c.Request.Context()); err != nil {
		if errors.Is(err, logic.ErrConsoleLogUnavailable) {
			c.String(http.StatusNotFound, err.Error())
			return
		}
		FailWithError(c, http.StatusConflict, "无法清空 console.log，请检查文件占用和写入权限")
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func PreviewSourceModLogCleanup(c *gin.Context) {
	if !requireLogAdmin(c) {
		return
	}

	var filter logic.SourceModLogCleanupFilter
	if err := c.ShouldBindJSON(&filter); err != nil {
		c.String(http.StatusBadRequest, "请求参数无效")
		return
	}
	preview, err := logic.PreviewSourceModLogCleanup(time.Now(), filter)
	if err != nil {
		if errors.Is(err, logic.ErrInvalidSourceModLogCleanupFilter) {
			c.String(http.StatusBadRequest, err.Error())
			return
		}
		FailWithError(c, http.StatusInternalServerError, "预览日志清理失败: %v", err)
		return
	}
	c.JSON(http.StatusOK, preview)
}

func DeleteSourceModLogs(c *gin.Context) {
	if !requireLogAdmin(c) {
		return
	}

	var request sourceModLogDeleteRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		c.String(http.StatusBadRequest, "请求参数无效")
		return
	}
	defer LogOp(c, sourceModLogDeleteAuditDetail(request.Files))()

	result, err := logic.DeleteSourceModLogs(time.Now(), request.Files)
	if err != nil {
		if errors.Is(err, logic.ErrInvalidSourceModLogName) {
			c.String(http.StatusBadRequest, err.Error())
			return
		}
		FailWithError(c, http.StatusInternalServerError, "删除日志失败: %v", err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func requireLogAdmin(c *gin.Context) bool {
	if c.GetString("role") != middlewares.RoleAdmin {
		c.String(http.StatusForbidden, "仅管理员可以管理日志文件")
		return false
	}
	return true
}

func sourceModLogDeleteAuditDetail(files []logic.SourceModLogDeleteTarget) string {
	const maxNames = 10
	names := make([]string, 0, min(len(files), maxNames))
	for i, file := range files {
		if i >= maxNames {
			break
		}
		names = append(names, file.Name)
	}
	detail := fmt.Sprintf("删除 SourceMod 日志文件，共 %d 个", len(files))
	if len(names) > 0 {
		detail += ": " + strings.Join(names, ", ")
	}
	if len(files) > maxNames {
		detail += fmt.Sprintf(" 等 %d 个", len(files))
	}
	return detail
}

func StreamSourceModLog(c *gin.Context) {
	switch c.Query("source") {
	case "console":
		if !requireLogAdmin(c) {
			return
		}
		if _, present := c.GetQuery("file"); present {
			c.String(http.StatusBadRequest, "控制台日志不接收文件名")
			return
		}
		file, err := logic.OpenConsoleLog(c.Request.Context())
		if err != nil {
			c.String(http.StatusNotFound, logic.ErrConsoleLogUnavailable.Error())
			return
		}
		defer file.Close()
		streamLog(c, file, true)
		return
	case "", "sourcemod":
	default:
		c.String(http.StatusBadRequest, "无效的日志来源")
		return
	}
	if err := middlewares.RevalidateAuth(c); err != nil {
		authCodeError(c, err)
		return
	}
	filename := c.Query("file")

	if err := logic.ValidateSourceModLogName(filename); err != nil {
		c.String(http.StatusBadRequest, "invalid log filename")
		return
	}

	root, err := os.OpenRoot(logic.SourceModLogsDir())
	if err != nil {
		c.String(http.StatusInternalServerError, "open log directory: %v", err)
		return
	}
	defer root.Close()
	info, err := root.Lstat(filename)
	if err != nil {
		if os.IsNotExist(err) {
			c.String(http.StatusNotFound, "log file not found")
			return
		}
		c.String(http.StatusInternalServerError, err.Error())
		return
	}
	if !info.Mode().IsRegular() {
		c.String(http.StatusBadRequest, "only regular log files are allowed")
		return
	}

	file, err := root.Open(filename)
	if err != nil {
		c.String(http.StatusInternalServerError, err.Error())
		return
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || os.SameFile(opened, logic.ConsoleLogIdentity()) {
		c.String(http.StatusNotFound, "log file not found")
		return
	}
	streamLog(c, file, false)
}

func streamLog(c *gin.Context, file *os.File, console bool) {
	// Set SSE headers
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-store")
	c.Header("X-Accel-Buffering", "no")
	c.Header("Connection", "keep-alive")

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		c.String(http.StatusInternalServerError, "streaming not supported")
		return
	}

	generation := logic.ConsoleLogGeneration()
	fileInfo, err := file.Stat()
	if err != nil {
		c.String(http.StatusInternalServerError, err.Error())
		return
	}

	// Use the same snapshot boundary for history and subsequent reads so
	// writes arriving during the initial response are not skipped.
	pos := fileInfo.Size()
	history, err := recentLogLines(file, pos)
	if err != nil {
		c.String(http.StatusInternalServerError, "读取日志失败")
		return
	}
	flusher.Flush()
	for _, line := range history {
		if c.Request.Context().Err() != nil || (console && generation != logic.ConsoleLogGeneration()) {
			break
		}
		sendSSELine(c, decodeLogLine(line), flusher)
	}
	nextCheck := time.Now().Add(5 * time.Second)
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case now := <-ticker.C:
			if err := middlewares.RevalidateAuth(c); err != nil {
				c.SSEvent("auth-expired", gin.H{"message": "授权已失效"})
				flusher.Flush()
				return
			}
			if console && !now.Before(nextCheck) {
				if !logic.ConsoleLogActive(c.Request.Context(), file) {
					c.SSEvent("unavailable", gin.H{})
					flusher.Flush()
					return
				}
				nextCheck = now.Add(5 * time.Second)
			}
			currentGeneration := logic.ConsoleLogGeneration()
			info, err := file.Stat()
			if err != nil {
				sendSSELine(c, "读取日志失败", flusher)
				return
			}
			if info.Size() < pos || (console && generation != currentGeneration) {
				pos = 0
				generation = currentGeneration
				if console {
					c.SSEvent("reset", gin.H{})
					flusher.Flush()
				}
			}
			if info.Size() <= pos {
				continue
			}
			s := bufio.NewScanner(io.NewSectionReader(file, pos, info.Size()-pos))
			s.Buffer(nil, 1024*1024)
			for s.Scan() {
				if c.Request.Context().Err() != nil || (console && generation != logic.ConsoleLogGeneration()) {
					break
				}
				sendSSELine(c, decodeLogLine(s.Bytes()), flusher)
			}
			pos = info.Size()
			if err := s.Err(); err != nil {
				sendSSELine(c, fmt.Sprintf("读取日志失败: %v", err), flusher)
			}
		case <-c.Request.Context().Done():
			return
		}
	}
}

func recentLogLines(file *os.File, size int64) ([][]byte, error) {
	const maxHistory = 200 * 1024
	start := max(0, size-maxHistory)
	buf := make([]byte, size-start)
	n, err := file.ReadAt(buf, start)
	if err != nil && err != io.EOF {
		return nil, err
	}
	buf = buf[:n]
	if start > 0 {
		_, buf, _ = bytes.Cut(buf, []byte{'\n'})
	}
	if len(buf) == 0 {
		return nil, nil
	}
	lines := bytes.Split(bytes.TrimSuffix(buf, []byte{'\n'}), []byte{'\n'})
	return lines[max(0, len(lines)-200):], nil
}
