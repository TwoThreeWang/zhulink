package services

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
	"zhulink/internal/db"
	"zhulink/internal/utils"
)

// 全站热度分的定时重算间隔。一次重算只有一条统计查询和几条批量 UPDATE，可以跑得比较勤
const scoreRefreshInterval = 10 * time.Minute

// scoreUpdateChunk 每条批量 UPDATE 最多写多少篇帖子的分数
const scoreUpdateChunk = 500

// RankingService 提供异步计算和更新帖子 Score 的服务
type RankingService struct {
	queue   chan uint // 待更新的帖子 ID 队列
	pending map[uint]bool
	mu      sync.Mutex
	done    chan struct{}
}

var (
	rankingService *RankingService
	once           sync.Once
)

// GetRankingService 获取单例排名服务
func GetRankingService() *RankingService {
	once.Do(func() {
		rankingService = &RankingService{
			queue:   make(chan uint, 1000), // 缓冲队列，防止阻塞
			pending: make(map[uint]bool),
			done:    make(chan struct{}),
		}
		go rankingService.worker(rankingService.done)
	})
	return rankingService
}

// ScheduleUpdate 将帖子加入更新队列（异步），已在队列里的帖子不重复加入
func (s *RankingService) ScheduleUpdate(postID uint) {
	s.mu.Lock()
	if s.pending[postID] {
		s.mu.Unlock()
		return
	}
	s.pending[postID] = true
	s.mu.Unlock()

	select {
	case s.queue <- postID:
	default:
		s.mu.Lock()
		delete(s.pending, postID)
		s.mu.Unlock()
		log.Printf("排名更新队列已满，跳过帖子 %d", postID)
	}
}

// worker 收集一批（最多 50 个，或每 500ms）帖子后一起重算
func (s *RankingService) worker(done chan struct{}) {
	batch := make([]uint, 0, 50)
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	flush := func() {
		if len(batch) > 0 {
			s.processBatch(batch)
			batch = batch[:0]
		}
	}
	for {
		select {
		case <-done:
			// 停机前把队列里剩下的处理完
			for {
				select {
				case postID := <-s.queue:
					batch = append(batch, postID)
				default:
					flush()
					log.Println("排名 worker 已成功刷新缓冲并停止")
					return
				}
			}
		case postID := <-s.queue:
			batch = append(batch, postID)
			if len(batch) >= 50 {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}

// processBatch 重算一批帖子的分数；单批出错（包括 panic）只记日志，worker 继续运行
func (s *RankingService) processBatch(postIDs []uint) {
	defer func() {
		s.mu.Lock()
		for _, id := range postIDs {
			delete(s.pending, id)
		}
		s.mu.Unlock()
	}()
	defer utils.RecoverPanic("重算帖子分数")

	if _, err := refreshScores(postIDs); err != nil {
		log.Printf("重算帖子分数失败 (%d 篇): %v", len(postIDs), err)
	}
}

// Shutdown 停止 RankingService 的后台 worker
func (s *RankingService) Shutdown() {
	select {
	case <-s.done:
		return
	default:
		close(s.done)
	}
}

// StartScheduledScoreUpdate 启动时重算一次全站分数，之后每 scoreRefreshInterval 一次。
// 热度分随时间衰减，没有新互动的帖子也要定时重算排名才会变化
func (s *RankingService) StartScheduledScoreUpdate(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(scoreRefreshInterval)
		defer ticker.Stop()
		for {
			refreshAllScores()
			select {
			case <-ctx.Done():
				log.Println("定时分数更新任务已停止")
				return
			case <-ticker.C:
			}
		}
	}()
}

func refreshAllScores() {
	defer utils.RecoverPanic("定时重算全站分数")
	start := time.Now()
	changed, err := refreshScores(nil)
	if err != nil {
		log.Printf("定时重算全站分数失败: %v", err)
		return
	}
	log.Printf("定时重算全站分数完成：%d 篇有变化，用时 %v", changed, time.Since(start).Round(time.Millisecond))
}

// postStats 计算热度分需要的数据
type postStats struct {
	ID        uint
	CreatedAt time.Time
	Views     int
	Score     int
	Up        int
	Down      int
	Collects  int
	Comments  int
}

// refreshScores 重算帖子分数并写回有变化的，返回写回的篇数；ids 为空表示全部未删除的帖子。
// 统计用一条查询完成（原来每篇帖子 5 条），写回按 scoreUpdateChunk 分批，每批一条 UPDATE
func refreshScores(ids []uint) (int, error) {
	stats, err := loadPostStats(ids)
	if err != nil {
		return 0, fmt.Errorf("统计互动数: %w", err)
	}

	type change struct {
		id    uint
		score int
	}
	var changes []change
	for _, p := range stats {
		// Score 存整数，ScaleFactor 已放大保证区分度
		score := int(utils.CalculateScore(p.CreatedAt, p.Up, p.Down, p.Collects, p.Views, p.Comments))
		if score != p.Score {
			changes = append(changes, change{p.ID, score})
		}
	}

	for i := 0; i < len(changes); i += scoreUpdateChunk {
		chunk := changes[i:min(i+scoreUpdateChunk, len(changes))]
		var sql strings.Builder
		args := make([]interface{}, 0, 2*len(chunk))
		sql.WriteString("UPDATE posts SET score = v.score FROM (VALUES ")
		for j, c := range chunk {
			if j > 0 {
				sql.WriteString(", ")
			}
			sql.WriteString("(?::bigint, ?::bigint)")
			args = append(args, c.id, c.score)
		}
		// 只改 score，不动 updated_at（站点地图的 lastmod 用它）
		sql.WriteString(") AS v(id, score) WHERE posts.id = v.id")
		if err := db.DB.Exec(sql.String(), args...).Error; err != nil {
			return i, fmt.Errorf("写回分数: %w", err)
		}
	}
	return len(changes), nil
}

// loadPostStats 一条查询取出帖子及其点赞、点踩、收藏、评论数
func loadPostStats(ids []uint) ([]postStats, error) {
	// 指定了帖子时，子查询里也先按帖子过滤，不必统计整张表
	filter, args := "", []interface{}{}
	if len(ids) > 0 {
		filter, args = " AND post_id IN ?", []interface{}{ids}
	}
	q := db.DB.Table("posts AS p").
		Select(`p.id, p.created_at, p.views, p.score,
			COALESCE(v.up, 0) AS up, COALESCE(v.down, 0) AS down,
			COALESCE(b.n, 0) AS collects, COALESCE(c.n, 0) AS comments`).
		Joins(`LEFT JOIN (SELECT post_id, COUNT(*) FILTER (WHERE value = 1) AS up, COUNT(*) FILTER (WHERE value = -1) AS down
			FROM votes WHERE post_id IS NOT NULL`+filter+` GROUP BY post_id) v ON v.post_id = p.id`, args...).
		Joins(`LEFT JOIN (SELECT post_id, COUNT(*) AS n FROM bookmarks WHERE true`+filter+` GROUP BY post_id) b ON b.post_id = p.id`, args...).
		Joins(`LEFT JOIN (SELECT post_id, COUNT(*) AS n FROM comments WHERE true`+filter+` GROUP BY post_id) c ON c.post_id = p.id`, args...).
		Where("p.deleted_at IS NULL")
	if len(ids) > 0 {
		q = q.Where("p.id IN ?", ids)
	}
	var stats []postStats
	return stats, q.Scan(&stats).Error
}
