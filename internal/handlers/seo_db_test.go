package handlers

import (
	"encoding/xml"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"zhulink/internal/db"
	"zhulink/internal/middleware"
	"zhulink/internal/models"

	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// ZHULINK_TEST_DB=1 时使用已初始化的测试库，只复制表结构，所有写入均限于事务内的临时表。
func TestSEOPostgres(t *testing.T) {
	if os.Getenv("ZHULINK_TEST_DB") != "1" {
		t.Skip("set ZHULINK_TEST_DB=1 to run PostgreSQL tests")
	}
	gin.SetMode(gin.TestMode)
	env, err := godotenv.Read("../../.env")
	if err != nil || env["DATABASE_URL"] == "" {
		t.Fatal("测试库未配置")
	}
	d, err := gorm.Open(postgres.Open(env["DATABASE_URL"]), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal("无法连接测试库")
	}
	pool, err := d.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx := d.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	exec := func(sql string) {
		t.Helper()
		if err := tx.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"posts", "users", "nodes"} {
		exec("CREATE TEMP TABLE " + table + " ON COMMIT DROP AS SELECT * FROM public." + table + " WITH NO DATA")
	}
	exec("SET LOCAL search_path TO pg_temp, pg_catalog")
	exec("INSERT INTO nodes (id,name) VALUES (1,'A&B'), (2,'hidden')")
	exec("INSERT INTO users (id,username) VALUES (1,'user1'), (2,'user2')")
	exec(`INSERT INTO posts (id,pid,title,user_id,node_id,index_status,deleted_at,created_at,updated_at,views) VALUES
		(1,'normal','one',1,1,'indexable',NULL,now(),now(),0),
		(2,'lowvalue','two',2,2,'noindex',NULL,now(),now(),0),
		(3,'blocked','three',2,2,'blocked',NULL,now(),now(),0),
		(4,'deleted','four',2,2,'indexable',now(),now(),now(),0),
		(5,'legacy','five',1,1,NULL,NULL,now(),now(),0),
		(6,'blank','six',1,1,'',NULL,now(),now(),0)`)
	old := db.DB
	db.DB = tx
	defer func() { db.DB = old; InvalidateSEOCache() }()
	InvalidateSEOCache()
	t.Setenv("SITE_URL", "https://example.test")
	for _, id := range []uint{1, 2} {
		for _, filter := range []models.Post{{NodeID: id}, {UserID: id}} {
			ok, err := hasIndexablePost(filter)
			if err != nil || ok != (id == 1) {
				t.Fatalf("node=%d user=%d exists=%t err=%v", filter.NodeID, filter.UserID, ok, err)
			}
		}
	}
	h := NewSEOHandler()
	r := gin.New()
	r.GET("/sitemap.xml", h.SitemapIndex)
	r.GET("/sitemap-static.xml", h.SitemapStaticXML)
	r.GET("/sitemap-posts/:page", h.SitemapPostsXML)
	r.GET("/feed.xml", h.RSSFeed)
	get := func(path string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != status {
			t.Fatalf("%s status=%d want %d", path, w.Code, status)
		}
		checkNoStore(t, w)
		if status == 200 {
			if err := xml.Unmarshal(w.Body.Bytes(), new(any)); err != nil {
				t.Fatalf("%s: %v", path, err)
			}
		}
		return w.Body.String()
	}
	if !strings.Contains(get("/sitemap.xml", 200), "/sitemap-posts/1.xml") {
		t.Error("missing shard")
	}
	static := get("/sitemap-static.xml", 200)
	if !strings.Contains(static, "/t/A&amp;B") || strings.Contains(static, "/t/hidden") {
		t.Error("unexpected sitemap nodes")
	}
	get("/sitemap-posts/2.xml", 404)
	feed, shard := get("/feed.xml", 200), get("/sitemap-posts/1.xml", 200)
	for _, pid := range []string{"normal", "lowvalue", "blocked", "deleted", "legacy", "blank"} {
		public := pid != "blocked" && pid != "deleted"
		if strings.Contains(feed, "/p/"+pid) != public || strings.Contains(shard, "/p/"+pid) != (public && pid != "lowvalue") {
			t.Errorf("unexpected RSS or sitemap visibility for %s", pid)
		}
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	oldLimiter := viewLimiter
	viewLimiter = middleware.NewLimiter(1, time.Hour)
	defer func() { viewLimiter = oldLimiter }()
	for _, addr := range []string{"192.0.2.1:1234", "192.0.2.1:1235", "192.0.2.2:1234"} {
		c.Request = httptest.NewRequest("GET", "/p/normal", nil)
		c.Request.RemoteAddr = addr
		countView(c, 1, "normal")
	}
	var views int
	if err := tx.Raw("SELECT views FROM posts WHERE id=1").Scan(&views).Error; err != nil || views != 2 {
		t.Fatalf("views=%d err=%v", views, err)
	}
	if !deletePost(c, &models.Post{ID: 1, Pid: "normal"}) {
		t.Fatalf("delete failed: %d", w.Code)
	}
	if strings.Contains(get("/feed.xml", 200), "/p/normal") || strings.Contains(get("/sitemap-posts/1.xml", 200), "/p/normal") {
		t.Error("deleted post still visible")
	}
}
