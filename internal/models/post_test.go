package models

import (
	"strings"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// 列表查询加 OmitHeavy 后生成的 SQL 不能再带正文和向量列（DryRun 不连数据库）
func TestOmitHeavySQL(t *testing.T) {
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: "host=127.0.0.1 port=1"}), &gorm.Config{DryRun: true, DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	var posts []Post
	sql := db.Scopes(OmitHeavy).Where("node_id = ?", 1).Order("created_at DESC").Limit(30).Find(&posts).Statement.SQL.String()
	for _, col := range []string{`"content"`, `"vector_text"`, `"embedding"`} {
		if strings.Contains(sql, col) {
			t.Errorf("SQL 仍包含 %s: %s", col, sql)
		}
	}
	if !strings.Contains(sql, `"title"`) || strings.Contains(sql, "*") {
		t.Errorf("应显式列出其余列: %s", sql)
	}
}
