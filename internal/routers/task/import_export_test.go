package task

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/goccy/go-yaml"
	"github.com/gocronx-team/gocron/internal/models"
	"github.com/gocronx-team/gocron/internal/service"
	"github.com/ncruces/go-sqlite3/gormlite"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func setupImportExportRouter(t *testing.T) (*gin.Engine, func()) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	// gocron 使用单数表名(SingularTable),测试 db 须一致,否则表名不匹配
	db, err := gorm.Open(gormlite.Open(":memory:"), &gorm.Config{
		NamingStrategy: schema.NamingStrategy{SingularTable: true},
	})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&models.Task{}, &models.TaskHost{}, &models.Host{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	original := models.Db
	models.Db = db
	r := gin.New()
	r.GET("/api/task/export", Export)
	r.POST("/api/task/import", Import)
	return r, func() { models.Db = original }
}

type envelope struct {
	Code int             `json:"code"`
	Data json.RawMessage `json:"data"`
}

func importTasksYAML(t *testing.T, r *gin.Engine, body string) ImportResult {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/task/import", strings.NewReader(body))
	req.Header.Set("Accept-Language", "en-US")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	var env envelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode import response: %v (body=%s)", err, w.Body.String())
	}
	if w.Code != http.StatusOK || env.Code != 0 {
		t.Fatalf("import failed (status=%d, body=%s)", w.Code, w.Body.String())
	}
	var res ImportResult
	if err := json.Unmarshal(env.Data, &res); err != nil {
		t.Fatalf("decode import result: %v", err)
	}
	return res
}

func TestImportCreatesTasksAndHostAssoc(t *testing.T) {
	r, cleanup := setupImportExportRouter(t)
	defer cleanup()

	if _, err := (&models.Host{Name: "node1", Port: 5921}).Create(); err != nil {
		t.Fatalf("seed host: %v", err)
	}

	body := `version: 1
tasks:
  - name: imp-http
    level: 1
    spec: "0 0 0 1 1 *"
    protocol: 1
    command: "http://example.com/ping"
    http_method: 1
  - name: imp-shell
    level: 1
    spec: "0 0 0 1 1 *"
    protocol: 2
    command: "echo hi"
    hosts: ["node1", "ghost-host"]
`
	req := httptest.NewRequest(http.MethodPost, "/api/task/import", strings.NewReader(body))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	var env envelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v (body=%s)", err, w.Body.String())
	}
	if env.Code != 0 {
		t.Fatalf("expected success, got code %d (%s)", env.Code, w.Body.String())
	}
	var res ImportResult
	_ = json.Unmarshal(env.Data, &res)
	if res.Created != 2 {
		t.Errorf("expected 2 created, got %d (msgs=%v)", res.Created, res.Messages)
	}

	list, _ := (&models.Task{}).List(models.CommonMap{"Page": 1, "PageSize": 100})
	if len(list) != 2 {
		t.Fatalf("expected 2 tasks in db, got %d", len(list))
	}
	// imp-shell 应关联到存在的 node1(ghost-host 被跳过)
	for _, tk := range list {
		if tk.Name == "imp-shell" {
			if len(tk.Hosts) != 1 || tk.Hosts[0].Name != "node1" {
				t.Errorf("imp-shell hosts = %+v, want [node1]", tk.Hosts)
			}
		}
	}
}

func TestImportSkipsDuplicateAndInvalid(t *testing.T) {
	r, cleanup := setupImportExportRouter(t)
	defer cleanup()

	// 预置一个同名任务
	if _, err := (&models.Task{Name: "dup", Level: models.TaskLevelParent, Spec: "0 0 0 1 1 *",
		Protocol: models.TaskHTTP, Command: "http://x", HttpMethod: models.TaskHTTPMethodGet,
		DependencyStatus: models.TaskDependencyStatusWeak, Status: models.Enabled}).Create(); err != nil {
		t.Fatalf("seed task: %v", err)
	}

	body := `version: 1
tasks:
  - name: dup
    level: 1
    spec: "0 0 0 1 1 *"
    protocol: 1
    command: "http://y"
  - name: bad-proto
    level: 1
    protocol: 9
    command: "x"
  - name: no-cmd
    level: 1
    protocol: 1
`
	req := httptest.NewRequest(http.MethodPost, "/api/task/import", strings.NewReader(body))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	var env envelope
	_ = json.Unmarshal(w.Body.Bytes(), &env)
	var res ImportResult
	_ = json.Unmarshal(env.Data, &res)
	if res.Created != 0 {
		t.Errorf("expected 0 created (all invalid/dup), got %d", res.Created)
	}
	if res.Skipped != 3 {
		t.Errorf("expected 3 skipped, got %d (msgs=%v)", res.Skipped, res.Messages)
	}
}

func TestExportRoundTrip(t *testing.T) {
	r, cleanup := setupImportExportRouter(t)
	defer cleanup()

	if _, err := (&models.Task{Name: "exp-1", Level: models.TaskLevelParent, Spec: "0 0 0 1 1 *",
		Protocol: models.TaskHTTP, Command: "http://z", HttpMethod: models.TaskHTTPMethodGet,
		NotifyStatus: 5, NotifyKeyword: "ERR", NotifyKeywordRegex: 1, NotifyKeywordExclude: "ERR: ignored",
		NotifyKeywordLineMode: 1, NotifySuccessText: "成功", NotifyFailureText: "失败",
		DependencyStatus: models.TaskDependencyStatusWeak, Status: models.Enabled}).Create(); err != nil {
		t.Fatalf("seed: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/task/export", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}

	var doc yamlDoc
	if err := yaml.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatalf("export not valid yaml: %v", err)
	}
	if len(doc.Tasks) != 1 || doc.Tasks[0].Name != "exp-1" {
		t.Fatalf("unexpected export: %+v", doc.Tasks)
	}
	// 关键字段(含新的 notify 位掩码 + 正则 + 排除关键字)应完整保留
	yt := doc.Tasks[0]
	if yt.NotifyStatus != 5 || yt.NotifyKeyword != "ERR" || yt.NotifyKeywordRegex != 1 ||
		yt.NotifyKeywordExclude != "ERR: ignored" || yt.NotifyKeywordLineMode != 1 ||
		yt.NotifySuccessText != "成功" || yt.NotifyFailureText != "失败" {
		t.Errorf("notify fields not preserved: %+v", yt)
	}
}

func TestImportPreservesNotifyKeywordExclude(t *testing.T) {
	r, cleanup := setupImportExportRouter(t)
	defer cleanup()

	body := `version: 1
tasks:
  - name: kw-task
    level: 1
    spec: "0 0 0 1 1 *"
    protocol: 1
    command: "http://x"
    notify_status: 4
    notify_keyword: "ERROR"
    notify_keyword_regex: 1
    notify_keyword_exclude: "ERROR: ignored"
    notify_keyword_line_mode: 1
    notify_success_text: "成功"
    notify_failure_text: "失败"
`
	req := httptest.NewRequest(http.MethodPost, "/api/task/import", strings.NewReader(body))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	var env envelope
	_ = json.Unmarshal(w.Body.Bytes(), &env)
	var res ImportResult
	_ = json.Unmarshal(env.Data, &res)
	if res.Created != 1 {
		t.Fatalf("expected 1 created, got %d (msgs=%v)", res.Created, res.Messages)
	}

	var loaded models.Task
	if err := models.Db.Where("name = ?", "kw-task").First(&loaded).Error; err != nil {
		t.Fatalf("load imported task: %v", err)
	}
	if loaded.NotifyStatus != 4 || loaded.NotifyKeyword != "ERROR" ||
		loaded.NotifyKeywordRegex != 1 || loaded.NotifyKeywordExclude != "ERROR: ignored" ||
		loaded.NotifyKeywordLineMode != 1 || loaded.NotifySuccessText != "成功" || loaded.NotifyFailureText != "失败" {
		t.Errorf("imported notify fields wrong: %+v", loaded)
	}
}

func TestExportImportKeepsDisabledAndSecretNames(t *testing.T) {
	r, cleanup := setupImportExportRouter(t)
	defer cleanup()

	if _, err := (&models.Task{Name: "paused", Level: models.TaskLevelParent, Spec: "0 0 3 * * *",
		Protocol: models.TaskHTTP, Command: "http://z", HttpMethod: models.TaskHTTPMethodGet,
		SecretNames: "S3_KEY", DependencyStatus: models.TaskDependencyStatusWeak, Status: models.Disabled}).Create(); err != nil {
		t.Fatalf("seed: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/task/export", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	exported := w.Body.String()

	if err := models.Db.Where("name = ?", "paused").Delete(&models.Task{}).Error; err != nil {
		t.Fatalf("delete: %v", err)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/task/import", strings.NewReader(exported))
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)

	var loaded models.Task
	if err := models.Db.Where("name = ?", "paused").First(&loaded).Error; err != nil {
		t.Fatalf("load imported task: %v (export: %s, import: %s)", err, exported, w.Body.String())
	}
	if loaded.Status != models.Disabled || loaded.SecretNames != "S3_KEY" {
		t.Errorf("status=%d secret_names=%q, want disabled and S3_KEY", loaded.Status, loaded.SecretNames)
	}
}

func TestImportSkipsDuplicateDisabledTask(t *testing.T) {
	r, cleanup := setupImportExportRouter(t)
	defer cleanup()

	const body = `version: 1
tasks:
  - name: paused
    level: 1
    spec: "0 0 0 1 1 *"
    protocol: 1
    command: "http://x"
`
	disabledBody := body + "    disabled: true\n"
	if res := importTasksYAML(t, r, disabledBody); res.Created != 1 || res.Skipped != 0 {
		t.Fatalf("initial import = %+v, want one created", res)
	}
	for _, retry := range []string{disabledBody, body} {
		res := importTasksYAML(t, r, retry)
		if res.Created != 0 || res.Skipped != 1 || !slices.Equal(res.Messages, []string{"paused: already exists, skipped"}) {
			t.Errorf("duplicate import = %+v, want one skipped as duplicate", res)
		}
	}

	var tasks []models.Task
	if err := models.Db.Where("name = ?", "paused").Find(&tasks).Error; err != nil {
		t.Fatalf("load paused tasks: %v", err)
	}
	if len(tasks) != 1 || tasks[0].Status != models.Disabled {
		t.Errorf("found %d paused tasks, want exactly one disabled task", len(tasks))
	}
}

func TestImportValidatesSecretNames(t *testing.T) {
	r, cleanup := setupImportExportRouter(t)
	defer cleanup()

	atLimit := strings.Repeat("A", 512)
	doc := yamlDoc{Version: 1}
	for _, tt := range []struct {
		name        string
		secretNames string
	}{
		{name: "bad-prefix", secretNames: "1BAD"},
		{name: "bad-characters", secretNames: "BAD-NAME"},
		{name: "too-long", secretNames: atLimit + "A"},
		{name: "at-limit", secretNames: atLimit + ", " + atLimit},
	} {
		doc.Tasks = append(doc.Tasks, yamlTask{
			Name: tt.name, SecretNames: tt.secretNames, Level: int8(models.TaskLevelChild),
			Protocol: int8(models.TaskHTTP), Command: "http://x",
		})
	}
	body, err := yaml.Marshal(doc)
	if err != nil {
		t.Fatalf("encode import YAML: %v", err)
	}
	res := importTasksYAML(t, r, string(body))
	wantMessages := []string{
		"bad-prefix: invalid secret_names",
		"bad-characters: invalid secret_names",
		"too-long: secret_names must be at most 512 bytes after normalization",
	}
	if res.Created != 1 || res.Skipped != 3 || !slices.Equal(res.Messages, wantMessages) {
		t.Errorf("import = %+v, want one created and three validation skips (%v)", res, wantMessages)
	}
	var tasks []models.Task
	if err := models.Db.Find(&tasks).Error; err != nil {
		t.Fatalf("load imported tasks: %v", err)
	}
	if len(tasks) != 1 || tasks[0].Name != "at-limit" || tasks[0].SecretNames != atLimit {
		t.Errorf("found %d tasks, want only the task with a normalized 512-byte whitelist", len(tasks))
	}
}

func TestImportSchedulesOnlyEnabledParentTasks(t *testing.T) {
	r, cleanup := setupImportExportRouter(t)
	defer cleanup()
	if err := models.Db.AutoMigrate(&models.Setting{}); err != nil {
		t.Fatalf("migrate scheduler settings: %v", err)
	}
	service.ServiceTask.StartScheduler()
	defer service.ServiceTask.StopScheduler()

	const body = `version: 1
tasks:
  - name: paused
    level: 1
    spec: "0 0 0 1 1 *"
    protocol: 1
    command: "http://x"
    disabled: true
  - name: old-file
    level: 1
    spec: "0 0 0 1 1 *"
    protocol: 1
    command: "http://x"
`
	if res := importTasksYAML(t, r, body); res.Created != 2 || res.Skipped != 0 {
		t.Fatalf("import = %+v, want two created", res)
	}
	for _, tt := range []struct {
		name   string
		status models.Status
	}{
		{name: "paused", status: models.Disabled},
		{name: "old-file", status: models.Enabled},
	} {
		var loaded models.Task
		if err := models.Db.Where("name = ?", tt.name).First(&loaded).Error; err != nil {
			t.Fatalf("load %s: %v", tt.name, err)
		}
		if loaded.Status != tt.status {
			t.Errorf("%s status = %d, want %d", tt.name, loaded.Status, tt.status)
		}
		// Bypass NextRunTime's status filter so a stray cron entry is visible.
		loaded.Status = models.Enabled
		scheduled := !service.ServiceTask.NextRunTime(loaded).IsZero()
		if scheduled != (tt.status == models.Enabled) {
			t.Errorf("%s scheduled = %v, want %v", tt.name, scheduled, tt.status == models.Enabled)
		}
	}
}
