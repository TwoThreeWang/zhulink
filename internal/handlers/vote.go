package handlers

import (
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"
	"time"
	"zhulink/internal/db"
	"zhulink/internal/middleware"
	"zhulink/internal/models"
	"zhulink/internal/services"
	"zhulink/internal/utils"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type VoteHandler struct{}

func NewVoteHandler() *VoteHandler {
	return &VoteHandler{}
}

const (
	downvoteMinPoints   = 10 // 和发帖门槛一致
	downvoteHourlyLimit = 20 // 每个用户每小时最多踩 20 次
)

var (
	downvoteLimiter = middleware.NewLimiter(downvoteHourlyLimit, time.Hour)
	// 每个用户 10 分钟内最多举报 5 次（每次举报都会给所有管理员发通知）
	reportLimiter = middleware.NewLimiter(5, 10*time.Minute)
)

// voteItem 投票/举报的对象。帖子和评论都换算出所属帖子，用于清缓存、重算分数和拼链接
type voteItem struct {
	Type     string // "post" 或 "comment"
	ID       uint
	PostID   uint
	Pid      string
	Title    string // 只有帖子有
	AuthorID uint
}

// loadVoteItem 解析并校验投票/举报对象：类型必须是 post 或 comment，对应的记录必须存在。
// 不通过时已写好响应，调用方直接 return
func loadVoteItem(c *gin.Context) (voteItem, bool) {
	item := voteItem{Type: c.Param("type")}
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil || (item.Type != "post" && item.Type != "comment") {
		c.Status(http.StatusBadRequest)
		return item, false
	}
	item.ID = uint(id)

	if item.Type == "post" {
		var post models.Post
		err = db.DB.Select("id", "pid", "title", "user_id").First(&post, item.ID).Error
		item.PostID, item.Pid, item.Title, item.AuthorID = post.ID, post.Pid, post.Title, post.UserID
	} else {
		var comment models.Comment
		err = db.DB.Select("id", "post_id", "user_id").
			Preload("Post", func(d *gorm.DB) *gorm.DB { return d.Select("id", "pid") }).
			First(&comment, item.ID).Error
		item.PostID, item.Pid, item.AuthorID = comment.PostID, comment.Post.Pid, comment.UserID
	}
	if err != nil {
		c.Status(http.StatusNotFound)
		return item, false
	}
	return item, true
}

// countVotes 对象当前的点赞（value=1）或点踩（value=-1）数
func countVotes(item voteItem, value int) int64 {
	var n int64
	db.DB.Model(&models.Vote{}).Where(item.Type+"_id = ? AND value = ?", item.ID, value).Count(&n)
	return n
}

// Vote 点赞
func (h *VoteHandler) Vote(c *gin.Context) {
	castVote(c, 1)
}

// Downvote 点踩：需要一定竹笋，并按用户限频
func (h *VoteHandler) Downvote(c *gin.Context) {
	castVote(c, -1)
}

// castVote 点赞（value=1）或点踩（value=-1），返回投票后的对应票数。
// 每人对同一对象只能投一票（唯一索引保证），重复投票或连点只返回当前票数，不报错
func castVote(c *gin.Context, value int) {
	user := currentUserOrLogin(c)
	if user == nil {
		return
	}
	item, ok := loadVoteItem(c)
	if !ok {
		return
	}

	uid := strconv.FormatUint(uint64(user.ID), 10)
	if value < 0 {
		if msg := restrictedMsg(user, "点踩"); msg != "" {
			c.String(http.StatusForbidden, msg)
			return
		}
		if user.Points < downvoteMinPoints {
			c.String(http.StatusForbidden, fmt.Sprintf("竹笋达到 %d 才能点踩", downvoteMinPoints))
			return
		}
		// 只读检查，真正投出去才计数：对已投过的对象再点不占次数
		if downvoteLimiter.Count(uid) >= downvoteHourlyLimit {
			c.String(http.StatusTooManyRequests, "点踩太频繁，请稍后再试")
			return
		}
	}

	vote := models.Vote{UserID: user.ID, Value: value}
	if item.Type == "post" {
		vote.PostID = &item.ID
	} else {
		vote.CommentID = &item.ID
	}
	// 已投过（包括并发的重复点击）时什么都不做，不会因为撞唯一索引返回 500
	res := db.DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&vote)
	if res.Error != nil {
		c.Status(http.StatusInternalServerError)
		return
	}

	if res.RowsAffected > 0 {
		invalidatePostCache(item.Pid)
		if item.Type == "post" {
			// 帖子的 score 是热度分，由排名服务按互动数整体重算
			services.GetRankingService().ScheduleUpdate(item.ID)
		} else {
			// 评论的 score 是赞减踩，个人主页的评论列表直接显示它
			db.DB.Model(&models.Comment{}).Where("id = ?", item.ID).UpdateColumn("score", gorm.Expr("score + ?", value))
		}
		if value < 0 {
			downvoteLimiter.Allow(uid)
		}
		awardVotePoints(item, user.ID, value)
	}

	c.String(http.StatusOK, strconv.FormatInt(countVotes(item, value), 10))
}

// awardVotePoints 投票成功后异步给作者加减竹笋；点踩的人自己也扣 1 点
func awardVotePoints(item voteItem, voterID uint, value int) {
	points, action := services.PointsPostLiked, services.ActionPostLiked
	switch {
	case item.Type == "post" && value < 0:
		points, action = services.PointsPostDownvoted, services.ActionPostDownvoted
	case item.Type == "comment" && value > 0:
		points, action = services.PointsCommentLiked, services.ActionCommentLiked
	case item.Type == "comment" && value < 0:
		points, action = services.PointsCommentDownvoted, services.ActionCommentDownvoted
	}
	utils.SafeGo("投票积分", func() {
		if item.AuthorID != 0 && item.AuthorID != voterID {
			_ = services.AddPoints(item.AuthorID, points, action)
		}
		if value < 0 {
			_ = services.AddPoints(voterID, services.PointsDownvoteOther, services.ActionDownvoteOther)
		}
	})
}

// currentUserOrLogin 取当前登录用户；未登录时让 HTMX 跳转登录页并返回 nil
func currentUserOrLogin(c *gin.Context) *models.User {
	if user, ok := c.Get(middleware.CheckUserKey); ok {
		return user.(*models.User)
	}
	c.Header("HX-Redirect", "/login")
	c.Status(http.StatusOK)
	return nil
}

func (h *VoteHandler) Report(c *gin.Context) {
	currentUser := currentUserOrLogin(c)
	if currentUser == nil {
		return
	}
	item, ok := loadVoteItem(c)
	if !ok {
		return
	}
	// 举报原因列宽 200，超长会写库失败
	reason := utils.TruncateRunes(strings.TrimSpace(c.PostForm("reason")), utils.MaxReasonRunes)

	if msg := restrictedMsg(currentUser, "举报"); msg != "" {
		c.String(http.StatusForbidden, msg)
		return
	}

	// 同一个人对同一内容只记一次举报，重复提交不再通知管理员
	var existing int64
	db.DB.Model(&models.Report{}).Where("user_id = ? AND item_type = ? AND item_id = ?", currentUser.ID, item.Type, item.ID).Count(&existing)
	if existing > 0 {
		c.String(http.StatusOK, "已举报")
		return
	}

	if !reportLimiter.Allow(strconv.FormatUint(uint64(currentUser.ID), 10)) {
		c.String(http.StatusTooManyRequests, "举报太频繁，请稍后再试")
		return
	}

	report := models.Report{
		UserID:   currentUser.ID,
		ItemType: item.Type,
		ItemID:   item.ID,
		ItemPid:  item.Pid,
		Reason:   reason,
	}
	if err := db.DB.Create(&report).Error; err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}

	// 异步向所有管理员发送举报通知
	utils.SafeGo("举报通知", func() {
		var admins []models.User
		if err := db.DB.Where("role = ?", "admin").Find(&admins).Error; err != nil {
			return
		}

		contentLink := "/p/" + item.Pid
		contentDesc := "一条评论"
		if item.Type == "post" {
			contentDesc = "文章《" + item.Title + "》"
		} else {
			contentLink += fmt.Sprintf("#comment-%d", item.ID)
		}

		safeContentDesc := html.EscapeString(contentDesc)
		safeReason := html.EscapeString(reason)
		for _, admin := range admins {
			notification := models.Notification{
				UserID:  admin.ID,
				ActorID: &currentUser.ID,
				Type:    models.NotificationTypeReport,
				Reason: fmt.Sprintf("举报了<a href=\"%s\" target=\"_blank\" class=\"text-moss font-medium hover:underline tracking-tight\">%s</a>,原因: %s",
					contentLink, safeContentDesc, safeReason),
			}
			db.DB.Create(&notification)
		}
	})

	c.String(http.StatusOK, "已举报")
}
