package api

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"unicode"

	"xder-chat-bot/server/internal/domain"
)

/*
 * 「角色立绘」插件的模型库管理面：列出 / 上传 / 切换当前模型 / 打开模型目录。
 *
 * 读文件的路由在 live2d.go 里（只读、只服务白名单扩展名）；这里只做管理动作，
 * 全部落在 <数据目录>/live2d/ 之内：
 *   live2d/models/<id>/                 模型文件本体
 *   live2d/models/<id>.descriptor.json  描述文件（模型名/署名/许可/manifest）
 *   live2d/current.json                 用户选中的模型（优先于 XDER_LIVE2D_MODEL）
 *
 * 模型素材仍然不进仓库、不随插件分发；这里只负责把它放进使用者的本机目录。
 */

const (
	live2dCurrentFileName = "current.json"
	live2dUploadMaxBytes  = 512 << 20
	live2dUploadMaxFiles  = 4000
)

// live2dModelsDir 是所有模型文件夹与描述文件的所在目录。
func (s *Server) live2dModelsDir() string {
	return filepath.Join(s.live2DDir(), live2dModelsDirName)
}

// live2dCurrentModel 读取用户选中的模型 id；没有选择时返回空串。
func (s *Server) live2dCurrentModel() string {
	raw, err := os.ReadFile(filepath.Join(s.live2DDir(), live2dCurrentFileName))
	if err != nil {
		return ""
	}
	var payload struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return ""
	}
	return strings.TrimSpace(payload.Model)
}

// writeLive2DCurrent 持久化用户选中的模型；传空串表示回到「按目录自动选择」。
func (s *Server) writeLive2DCurrent(id string) error {
	directory := s.live2DDir()
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return err
	}
	target := filepath.Join(directory, live2dCurrentFileName)
	payload, err := json.MarshalIndent(map[string]string{"model": id}, "", "  ")
	if err != nil {
		return err
	}
	temporary := target + ".tmp"
	if err := os.WriteFile(temporary, payload, 0o644); err != nil {
		return err
	}
	return os.Rename(temporary, target)
}

// live2dModelEntry 是模型列表里的一行。
type live2dModelEntry struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Manifest string `json:"manifest,omitempty"`
	Current  bool   `json:"current"`
	Files    int    `json:"files"`
	Bytes    int64  `json:"bytes"`
}

type live2dModelList struct {
	Directory string             `json:"directory"`
	Current   string             `json:"current"`
	Models    []live2dModelEntry `json:"models"`
}

// listLive2DModels 扫描描述文件，返回可切换的模型列表。
func (s *Server) listLive2DModels() live2dModelList {
	directory := s.live2dModelsDir()
	current := s.live2dCurrentModel()
	list := live2dModelList{Directory: directory, Current: current, Models: []live2dModelEntry{}}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return list
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), live2dDescriptorTail) {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), live2dDescriptorTail)
		item := live2dModelEntry{ID: id, Name: id}
		if raw, readErr := os.ReadFile(filepath.Join(directory, entry.Name())); readErr == nil {
			var descriptor struct {
				Name     string `json:"name"`
				Manifest string `json:"manifest"`
			}
			if json.Unmarshal(raw, &descriptor) == nil {
				if strings.TrimSpace(descriptor.Name) != "" {
					item.Name = descriptor.Name
				}
				item.Manifest = descriptor.Manifest
			}
		}
		if folder, statErr := os.Stat(filepath.Join(directory, id)); statErr == nil && folder.IsDir() {
			item.Files, item.Bytes = live2DFolderUsage(filepath.Join(directory, id))
		}
		list.Models = append(list.Models, item)
	}
	sort.Slice(list.Models, func(i, j int) bool { return list.Models[i].ID < list.Models[j].ID })
	// 「当前」以实际解析结果为准：没有 current.json 时按目录规则也会有一个默认模型。
	if resolved, err := live2DDescriptorName(directory); err == nil {
		resolvedID := strings.TrimSuffix(resolved, live2dDescriptorTail)
		list.Current = resolvedID
		for index := range list.Models {
			list.Models[index].Current = list.Models[index].ID == resolvedID
		}
	}
	return list
}

func live2DFolderUsage(directory string) (int, int64) {
	files := 0
	var bytes int64
	_ = filepath.Walk(directory, func(_ string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		files++
		bytes += info.Size()
		return nil
	})
	return files, bytes
}

// serveLive2DManage 处理 /live2d 下的写操作；返回 false 表示不是它管的路径。
func (s *Server) serveLive2DManage(writer *responseRecorder, request *http.Request) bool {
	path := strings.TrimPrefix(request.URL.Path, domain.APIPrefix+live2dAPIPrefix)
	switch path {
	case "/models":
		switch request.Method {
		case http.MethodGet:
			respondJSON(writer, http.StatusOK, s.listLive2DModels())
		case http.MethodPost:
			s.handleLive2DUpload(writer, request)
		default:
			respondError(writer, http.StatusMethodNotAllowed, "只支持 GET 与 POST")
		}
		return true
	case "/models/current":
		if request.Method != http.MethodPost {
			respondError(writer, http.StatusMethodNotAllowed, "只支持 POST")
			return true
		}
		s.handleLive2DSelect(writer, request)
		return true
	case "/open-folder":
		if request.Method != http.MethodPost {
			respondError(writer, http.StatusMethodNotAllowed, "只支持 POST")
			return true
		}
		s.handleLive2DOpenFolder(writer)
		return true
	}
	return false
}

func (s *Server) handleLive2DSelect(writer *responseRecorder, request *http.Request) {
	var payload struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(request.Body, 4096)).Decode(&payload); err != nil {
		respondError(writer, http.StatusBadRequest, "请求体不是合法的 JSON")
		return
	}
	id := strings.TrimSpace(payload.ID)
	if id != "" {
		descriptor := filepath.Join(s.live2dModelsDir(), id+live2dDescriptorTail)
		if info, err := os.Stat(descriptor); err != nil || info.IsDir() {
			respondError(writer, http.StatusNotFound, "没有这个模型的描述文件："+id)
			return
		}
	}
	if err := s.writeLive2DCurrent(id); err != nil {
		respondError(writer, http.StatusInternalServerError, "保存当前模型失败："+err.Error())
		return
	}
	respondJSON(writer, http.StatusOK, s.listLive2DModels())
}

func (s *Server) handleLive2DOpenFolder(writer *responseRecorder) {
	directory := s.live2dModelsDir()
	if err := os.MkdirAll(directory, 0o755); err != nil {
		respondError(writer, http.StatusInternalServerError, "创建模型目录失败："+err.Error())
		return
	}
	var command *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		command = exec.Command("explorer.exe", directory)
	case "darwin":
		command = exec.Command("open", directory)
	default:
		command = exec.Command("xdg-open", directory)
	}
	if err := command.Start(); err != nil {
		respondError(writer, http.StatusInternalServerError, "无法打开模型目录："+err.Error())
		return
	}
	_ = command.Process.Release()
	respondJSON(writer, http.StatusOK, map[string]any{"ok": true, "directory": directory})
}

func (s *Server) handleLive2DUpload(writer *responseRecorder, request *http.Request) {
	request.Body = http.MaxBytesReader(writer, request.Body, live2dUploadMaxBytes)
	if err := request.ParseMultipartForm(32 << 20); err != nil {
		respondError(writer, http.StatusBadRequest, "上传内容读取失败："+err.Error())
		return
	}
	defer func() {
		if request.MultipartForm != nil {
			_ = request.MultipartForm.RemoveAll()
		}
	}()
	files := request.MultipartForm.File["files"]
	if len(files) == 0 {
		respondError(writer, http.StatusBadRequest, "没有收到模型文件，请选择模型 zip 或模型文件")
		return
	}
	if len(files) > live2dUploadMaxFiles {
		respondError(writer, http.StatusBadRequest, "文件数量过多")
		return
	}
	staging, err := os.MkdirTemp(s.live2DDir(), ".upload-")
	if err != nil {
		respondError(writer, http.StatusInternalServerError, "无法创建临时目录："+err.Error())
		return
	}
	defer os.RemoveAll(staging)
	for _, header := range files {
		name := sanitizeLive2DFileName(header.Filename)
		if name == "" {
			continue
		}
		source, openErr := header.Open()
		if openErr != nil {
			respondError(writer, http.StatusBadRequest, "读取上传文件失败："+openErr.Error())
			return
		}
		target := filepath.Join(staging, name)
		if writeErr := writeFileFromReader(target, source); writeErr != nil {
			source.Close()
			respondError(writer, http.StatusInternalServerError, "写入上传文件失败："+writeErr.Error())
			return
		}
		source.Close()
	}
	entries, _ := os.ReadDir(staging)
	var root string
	if len(entries) == 1 && !entries[0].IsDir() && strings.HasSuffix(strings.ToLower(entries[0].Name()), ".zip") {
		extracted := filepath.Join(staging, ".unzipped")
		if err := unzipLive2D(filepath.Join(staging, entries[0].Name()), extracted); err != nil {
			respondError(writer, http.StatusBadRequest, "解压失败："+err.Error())
			return
		}
		root = extracted
	} else {
		root = staging
	}
	manifest, modelRoot, findErr := findLive2DManifest(root)
	if findErr != nil {
		respondError(writer, http.StatusBadRequest, findErr.Error())
		return
	}
	requested := strings.TrimSpace(request.FormValue("name"))
	base := requested
	if base == "" {
		base = strings.TrimSuffix(manifest, ".model3.json")
		base = strings.TrimSuffix(base, ".2048")
	}
	id := slugLive2DID(base)
	if id == "" {
		id = "model"
	}
	targetDirectory := s.live2dModelsDir()
	if err := os.MkdirAll(targetDirectory, 0o755); err != nil {
		respondError(writer, http.StatusInternalServerError, "创建模型目录失败："+err.Error())
		return
	}
	finalID := id
	for attempt := 2; ; attempt++ {
		if _, statErr := os.Stat(filepath.Join(targetDirectory, finalID)); errors.Is(statErr, os.ErrNotExist) {
			break
		}
		finalID = id + "-" + itoa(attempt)
	}
	if err := os.Rename(modelRoot, filepath.Join(targetDirectory, finalID)); err != nil {
		respondError(writer, http.StatusInternalServerError, "保存模型失败："+err.Error())
		return
	}
	descriptorPath := filepath.Join(targetDirectory, finalID+live2dDescriptorTail)
	if _, statErr := os.Stat(descriptorPath); errors.Is(statErr, os.ErrNotExist) {
		display := requested
		if display == "" {
			display = finalID
		}
		descriptor := map[string]any{
			"schemaVersion": 1,
			"id":            finalID,
			"name":          display,
			"attribution": map[string]string{
				"author": "由使用者自行上传，作者信息待补充",
				"source": "本机上传",
				"url":    "",
				"note":   "模型许可与署名由上传者负责，请在使用前补充完整",
			},
			"license":         map[string]string{"text": "未知：模型来自使用者上传，未经核实"},
			"redistributable": false,
			"rootPath":        "models/" + finalID,
			"manifest":        manifest,
			"notes":           "由插件设置页上传生成；rootPath 相对 live2d 目录。",
		}
		encoded, _ := json.MarshalIndent(descriptor, "", "  ")
		if writeErr := os.WriteFile(descriptorPath, encoded, 0o644); writeErr != nil {
			respondError(writer, http.StatusInternalServerError, "写入描述文件失败："+writeErr.Error())
			return
		}
	}
	if err := s.writeLive2DCurrent(finalID); err != nil {
		respondError(writer, http.StatusInternalServerError, "保存当前模型失败："+err.Error())
		return
	}
	respondJSON(writer, http.StatusCreated, s.listLive2DModels())
}

// findLive2DManifest 在解压结果里找 *.model3.json，并返回它所在的模型根目录。
func findLive2DManifest(root string) (string, string, error) {
	var found []string
	_ = filepath.Walk(root, func(current string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		if strings.HasSuffix(strings.ToLower(info.Name()), ".model3.json") {
			found = append(found, current)
		}
		return nil
	})
	if len(found) == 0 {
		return "", "", errors.New("模型里没有找到 *.model3.json，请确认上传的是 Live2D Cubism 4 模型")
	}
	sort.Strings(found)
	chosen := found[0]
	for _, candidate := range found {
		if strings.Contains(candidate, "2048") {
			chosen = candidate
			break
		}
	}
	return filepath.Base(chosen), filepath.Dir(chosen), nil
}

func unzipLive2D(archivePath, target string) error {
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return err
	}
	defer reader.Close()
	if len(reader.File) > live2dUploadMaxFiles {
		return errors.New("压缩包内文件过多")
	}
	base, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	for _, file := range reader.File {
		cleaned := sanitizeLive2DRelativePath(file.Name)
		if cleaned == "" {
			continue
		}
		path := filepath.Join(base, cleaned)
		if !strings.HasPrefix(path, base+string(filepath.Separator)) {
			return errors.New("压缩包包含越界路径")
		}
		if file.FileInfo().IsDir() {
			if err := os.MkdirAll(path, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		source, openErr := file.Open()
		if openErr != nil {
			return openErr
		}
		writeErr := writeFileFromReader(path, source)
		source.Close()
		if writeErr != nil {
			return writeErr
		}
	}
	return nil
}

func writeFileFromReader(target string, source io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	file, err := os.Create(target)
	if err != nil {
		return err
	}
	if _, err := io.Copy(file, source); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

// sanitizeLive2DFileName 只保留文件名部分，拒绝任何目录跳转。
func sanitizeLive2DFileName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = filepath.Base(name)
	if name == "." || name == ".." || name == "" {
		return ""
	}
	return name
}

// sanitizeLive2DRelativePath 保留压缩包内的相对目录，但剔除绝对路径与 .. 段。
func sanitizeLive2DRelativePath(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	parts := make([]string, 0, 8)
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." {
			continue
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, "/")
}

// slugLive2DID 生成安全的目录名：保留字母数字与 - _，其余折叠成 -。
func slugLive2DID(raw string) string {
	var builder strings.Builder
	previousDash := false
	for _, char := range strings.ToLower(strings.TrimSpace(raw)) {
		if unicode.IsLetter(char) || unicode.IsDigit(char) || char == '_' || char == '-' {
			builder.WriteRune(char)
			previousDash = false
			continue
		}
		if !previousDash {
			builder.WriteRune('-')
			previousDash = true
		}
	}
	return strings.Trim(builder.String(), "-")
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := make([]byte, 0, 4)
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}
