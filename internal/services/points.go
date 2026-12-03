package services

import (
	"errors"
	"math/rand"
	"time"
	"zhulink/internal/db"
	"zhulink/internal/models"
	"zhulink/internal/utils"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 积分动作常量
const (
	ActionPostCreate        = "发布帖子"
	ActionPostLiked         = "帖子获赞"
	ActionPostBookmarked    = "帖子被收藏"
	ActionPostUnbookmark    = "帖子取消收藏"
	ActionPostDownvoted     = "帖子被踩"
	ActionPostDeleted       = "删除帖子"
	ActionCommentCreate     = "发布评论"
	ActionCommentLiked      = "评论获赞"
	ActionCommentDownvoted  = "评论被踩"
	ActionCommentDeleted    = "删除评论"
	ActionDownvoteOther     = "踩了别人"
	ActionCheckIn           = "每日签到"
	ActionCheckInBonus      = "签到额外奖励"
	ActionContentVioloation = "内容违规惩罚"
)

// 积分值常量
const (
	PointsPostCreate       = 1
	PointsPostLiked        = 1
	PointsPostBookmarked   = 3
	PointsPostUnbookmark   = -3
	PointsPostDownvoted    = -3
	PointsPostDeleted      = -10
	PointsCommentCreate    = 1
	PointsCommentLiked     = 1
	PointsCommentDownvoted = -3
	PointsCommentDeleted   = -3
	PointsDownvoteOther    = -1
	PointsCheckIn          = 1
	PointsContentViolation = -1
)

// 每日限制
const (
	DailyPostLimit    int64 = 3 // 每天前3篇帖子有积分
	DailyCommentLimit int64 = 3 // 每天前3条评论有积分
)

// AddPoints 使用事务添加积分并记录明细
// 传入用户ID、积分变动值（正数增加，负数扣除）、动作描述
func AddPoints(userID uint, amount int, action string) error {
	return db.DB.Transaction(func(tx *gorm.DB) error {
		return addPointsTx(tx, userID, amount, action)
	})
}

func addPointsTx(tx *gorm.DB, userID uint, amount int, action string) error {
	// 1. 创建积分明细记录
	log := models.PointLog{
		UserID: userID,
		Amount: amount,
		Action: action,
	}
	if err := tx.Create(&log).Error; err != nil {
		return err
	}

	// 2. 更新用户积分余额
	return tx.Model(&models.User{}).
		Where("id = ?", userID).
		UpdateColumn("points", gorm.Expr("points + ?", amount)).
		Error
}

// LockUser 在事务里锁住用户行（SELECT ... FOR UPDATE）。
// 同一用户的并发请求在这里排队，"先检查、再写入"的逻辑才不会被并发绕过
func LockUser(tx *gorm.DB, userID uint) error {
	return tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").First(&models.User{}, userID).Error
}

// AddDailyLimitedPoints 加积分，但同一动作每天最多奖励 dailyLimit 次（发帖、评论的每日前 3 次）。
// 检查和写入在同一个事务里并锁住用户行，并发请求不能多领
func AddDailyLimitedPoints(userID uint, amount int, action string, dailyLimit int64) error {
	return db.DB.Transaction(func(tx *gorm.DB) error {
		if err := LockUser(tx, userID); err != nil {
			return err
		}
		startOfDay, endOfDay := getTodayRange()
		var count int64
		if err := tx.Model(&models.PointLog{}).
			Where("user_id = ? AND action = ? AND created_at >= ? AND created_at < ?", userID, action, startOfDay, endOfDay).
			Count(&count).Error; err != nil {
			return err
		}
		if count >= dailyLimit {
			return nil
		}
		return addPointsTx(tx, userID, amount, action)
	})
}

// AddPointsAsync 异步添加积分（在 goroutine 中调用）
func AddPointsAsync(userID uint, amount int, action string) {
	utils.SafeGo("异步积分", func() {
		_ = AddPoints(userID, amount, action)
	})
}

// getTodayRange 获取今日的开始和结束时间
func getTodayRange() (time.Time, time.Time) {
	now := time.Now()
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	endOfDay := startOfDay.Add(24 * time.Hour)
	return startOfDay, endOfDay
}

// countTodayPointLogs 统计今日指定动作的积分记录数
func countTodayPointLogs(userID uint, action string) int64 {
	startOfDay, endOfDay := getTodayRange()
	var count int64
	db.DB.Model(&models.PointLog{}).
		Where("user_id = ? AND action = ? AND created_at >= ? AND created_at < ?", userID, action, startOfDay, endOfDay).
		Count(&count)
	return count
}

// CheckPostPermission 检查用户发帖/评论权限及频率
// isComment: 是否为评论请求
// tx: 调用方应在事务里先 LockUser 再调用，并在同一事务里写入帖子/评论，否则并发请求能绕过间隔限制
func CheckPostPermission(tx *gorm.DB, user *models.User, isComment bool) error {
	// 1. 基本积分门槛：小于 10 积分不能发帖
	if !isComment && user.Points < 10 {
		return errors.New("您的等级还太低了（需 10 竹笋），多签到或评论攒攒分再来发帖吧 ~")
	}

	// 2. 确定频率限制
	var limit time.Duration
	if user.Points < 50 {
		limit = 10 * time.Minute
	} else {
		limit = 1 * time.Minute
	}

	// 3. 检查最近一条记录的创建时间
	var lastCreatedAt time.Time
	if isComment {
		var lastComment models.Comment
		err := tx.Where("user_id = ?", user.ID).Order("created_at DESC").Select("created_at").First(&lastComment).Error
		if err == nil {
			lastCreatedAt = lastComment.CreatedAt
		}
	} else {
		var lastPost models.Post
		err := tx.Where("user_id = ?", user.ID).Order("created_at DESC").Select("created_at").First(&lastPost).Error
		if err == nil {
			lastCreatedAt = lastPost.CreatedAt
		}
	}

	// 4. 校验间隔
	if !lastCreatedAt.IsZero() {
		elapsed := time.Since(lastCreatedAt)
		if elapsed < limit {
			var msg string
			if user.Points < 50 {
				msg = "您操作太快了，新手（<50竹笋）每 10 分钟只能发布一条内容。"
			} else {
				msg = "请慢一点，每分钟只能发布一条内容。"
			}
			return errors.New(msg)
		}
	}

	return nil
}

// HasCheckedInToday 检查用户今日是否已签到
func HasCheckedInToday(userID uint) bool {
	count := countTodayPointLogs(userID, ActionCheckIn)
	return count > 0
}

// CheckIn 每日签到，返回获得的积分和是否为首次签到
func CheckIn(userID uint) (points int, bonus int, alreadyCheckedIn bool, err error) {
	// 基础积分
	points = PointsCheckIn

	// 使用事务处理签到逻辑
	err = db.DB.Transaction(func(tx *gorm.DB) error {
		// 锁住用户行再检查今天是否已签到：并发的签到请求在这里排队，避免重复签到
		if err := LockUser(tx, userID); err != nil {
			return err
		}
		startOfDay, endOfDay := getTodayRange()
		var checkedIn int64
		if err := tx.Model(&models.PointLog{}).
			Where("user_id = ? AND action = ? AND created_at >= ? AND created_at < ?", userID, ActionCheckIn, startOfDay, endOfDay).
			Count(&checkedIn).Error; err != nil {
			return err
		}
		if checkedIn > 0 {
			alreadyCheckedIn = true
			return nil
		}
		// 记录基础签到积分
		baseLog := models.PointLog{
			UserID: userID,
			Amount: points,
			Action: ActionCheckIn,
		}
		if err := tx.Create(&baseLog).Error; err != nil {
			return err
		}

		// 中等概率（约30%）获得额外奖励
		if rand.Intn(100) < 30 {
			bonus = rand.Intn(3) + 1 // 1-3 额外竹笋
			bonusLog := models.PointLog{
				UserID: userID,
				Amount: bonus,
				Action: ActionCheckInBonus,
			}
			if err := tx.Create(&bonusLog).Error; err != nil {
				return err
			}
		}

		// 更新用户积分
		totalPoints := points + bonus
		if err := tx.Model(&models.User{}).
			Where("id = ?", userID).
			UpdateColumn("points", gorm.Expr("points + ?", totalPoints)).
			Error; err != nil {
			return err
		}

		return nil
	})

	if alreadyCheckedIn {
		return 0, 0, true, nil
	}
	return points, bonus, false, err
}
