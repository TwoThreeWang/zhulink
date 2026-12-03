package handlers

import (
	"fmt"
	"net/http"
	"strconv"
	"zhulink/internal/db"
	"zhulink/internal/models"
	"zhulink/internal/services"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm/clause"
)

type BookmarkHandler struct{}

func NewBookmarkHandler() *BookmarkHandler {
	return &BookmarkHandler{}
}

// Toggle 切换收藏状态 - 收藏/取消收藏
func (h *BookmarkHandler) Toggle(c *gin.Context) {
	currentUser := currentUserOrLogin(c)
	if currentUser == nil {
		return
	}

	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		c.Status(http.StatusBadRequest)
		return
	}
	postID := uint(id)

	// 检查文章是否存在
	var post models.Post
	if err := db.DB.Select("id", "pid", "user_id").First(&post, postID).Error; err != nil {
		c.Status(http.StatusNotFound)
		return
	}

	// 已收藏就取消，没收藏就加上；切换后的状态用于前端高亮
	var existing models.Bookmark
	wasBookmarked := db.DB.Where("user_id = ? AND post_id = ?", currentUser.ID, postID).First(&existing).Error == nil
	isBookmarked := !wasBookmarked
	if wasBookmarked {
		// 已收藏，取消收藏；并发重复请求只有真正删掉的那次才扣分
		if db.DB.Delete(&existing).RowsAffected > 0 && post.UserID != currentUser.ID {
			services.AddPointsAsync(post.UserID, services.PointsPostUnbookmark, services.ActionPostUnbookmark)
		}
	} else {
		// 未收藏，添加收藏。并发重复请求什么都不做，只有真正插入的那次才给作者加分
		bookmark := models.Bookmark{UserID: currentUser.ID, PostID: postID}
		res := db.DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&bookmark)
		if res.Error == nil && res.RowsAffected > 0 && post.UserID != currentUser.ID {
			services.AddPointsAsync(post.UserID, services.PointsPostBookmarked, services.ActionPostBookmarked)
		}
	}

	// 主动失效详情页缓存
	invalidatePostCache(post.Pid)

	// 异步更新帖子 Score
	services.GetRankingService().ScheduleUpdate(postID)

	// 获取当前收藏数
	var count int64
	db.DB.Model(&models.Bookmark{}).Where("post_id = ?", postID).Count(&count)

	// 返回更新后的HTML片段 - 匹配前端 #bookmark-content-{id} 的内容结构
	if isBookmarked {
		c.String(http.StatusOK, fmt.Sprintf(`
			<svg class="icon w-4 h-4 text-amber-500 fill-amber-500" aria-hidden="true"><use href="#i-bookmark"/></svg>
			<span>收藏 %d</span>`, count))
	} else {
		c.String(http.StatusOK, fmt.Sprintf(`
			<svg class="icon w-4 h-4 text-stone-400 group-hover:text-amber-500 transition-colors" aria-hidden="true"><use href="#i-bookmark"/></svg>
			<span>收藏 %d</span>`, count))
	}
}
