package models

import (
	"time"
	"zhulink/internal/utils"

	"github.com/pgvector/pgvector-go"
	"gorm.io/gorm"
)

const (
	PostIndexStatusIndexable = "indexable"
	PostIndexStatusNoIndex   = "noindex"
	PostIndexStatusBlocked   = "blocked"
)

type Post struct {
	ID             uint             `gorm:"primaryKey" json:"id"`
	Pid            string           `gorm:"uniqueIndex;size:20;not null" json:"pid"`
	UserID         uint             `gorm:"not null;index" json:"user_id"`
	User           User             `gorm:"constraint:OnUpdate:CASCADE,OnDelete:CASCADE;" json:"user"`
	NodeID         uint             `gorm:"not null;index;default:1" json:"node_id"`
	Node           Node             `gorm:"constraint:OnUpdate:CASCADE,OnDelete:RESTRICT;" json:"node"`
	Title          string           `gorm:"not null" json:"title"`
	URL            string           `json:"url"` // Optional
	Content        string           `gorm:"type:text" json:"content"`
	Score          int              `gorm:"default:0" json:"score"`
	Views          int              `gorm:"default:0" json:"views"`           // 浏览/点击量
	SourceType     string           `json:"source_type"`                      // e.g., "rss"
	IsTop          bool             `gorm:"default:false" json:"is_top"`      // 是否置顶
	SEOKeywords    string           `gorm:"type:text" json:"seo_keywords"`    // AI 生成的 SEO 关键词
	SEODescription string           `gorm:"type:text" json:"seo_description"` // AI 生成的 SEO 页面描述
	IndexStatus    string           `gorm:"size:20;default:'indexable';index" json:"index_status"`
	VectorText     string           `gorm:"type:text" json:"-"`        // 用于生成向量的拼接文本
	Embedding      *pgvector.Vector `gorm:"type:vector(768)" json:"-"` // 向量数据 (nomic-embed-text 为 768 维)
	CreatedAt      time.Time        `json:"created_at"`
	UpdatedAt      time.Time        `json:"updated_at"`
	DeletedAt      gorm.DeletedAt   `gorm:"index" json:"-"`

	// 非数据库字段，用于查询时填充
	CommentCount int  `gorm:"-" json:"comment_count"`
	UpvoteCount  int  `gorm:"-" json:"upvote_count"`
	IsNew        bool `gorm:"-" json:"-"` // 发布 48 小时内，列表里没人点赞时显示"新"
}

// SafeURL 返回可以放进页面的外链：只认 http/https，其余（如历史数据里的 javascript:）一律当作没有外链
func (p Post) SafeURL() string {
	if utils.IsHTTPURL(p.URL) {
		return p.URL
	}
	return ""
}

// OmitHeavy 跳过帖子行里体积最大、只有详情页和向量计算才用到的列：正文、向量文本、768 维向量。
// 列表、权限判断等只需要元数据的查询都应加上：db.DB.Scopes(models.OmitHeavy) 或 Preload("Post", models.OmitHeavy)
func OmitHeavy(db *gorm.DB) *gorm.DB {
	return db.Omit("content", "vector_text", "embedding")
}
