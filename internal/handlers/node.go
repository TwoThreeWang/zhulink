package handlers

import (
	"net/http"
	"strings"
	"sync"
	"time"
	"zhulink/internal/db"
	"zhulink/internal/models"

	"github.com/gin-gonic/gin"
	"zhulink/internal/utils"
)

type NodeHandler struct{}

func NewNodeHandler() *NodeHandler {
	return &NodeHandler{}
}

// 节点只在初始化时写入，几乎不变：缓存起来，省掉每个页面侧栏的一次查询
var nodeCache struct {
	sync.Mutex
	nodes   []models.Node
	expires time.Time
}

const nodeCacheTTL = 5 * time.Minute

// allNodes 按 id 排序的全部节点。返回的切片是共享的，调用方只能读
func allNodes() []models.Node {
	nodeCache.Lock()
	defer nodeCache.Unlock()
	if time.Now().Before(nodeCache.expires) {
		return nodeCache.nodes
	}
	var nodes []models.Node
	if err := db.DB.Order("id ASC").Find(&nodes).Error; err != nil {
		return nodeCache.nodes // 查询失败时沿用旧数据（首次失败为空）
	}
	nodeCache.nodes, nodeCache.expires = nodes, time.Now().Add(nodeCacheTTL)
	return nodes
}

// ListNodes 展示所有节点列表
func (h *NodeHandler) ListNodes(c *gin.Context) {
	nodes := allNodes()

	names := make([]string, len(nodes))
	for i, n := range nodes {
		names[i] = n.Name
	}

	Render(c, http.StatusOK, "node/list.html", gin.H{
		"Nodes":       nodes,
		"Title":       "节点",
		"Active":      "nodes",
		"Description": "ZhuLink 竹林的全部讨论节点：" + strings.Join(names, "、") + "。按兴趣找到你关心的话题。",
		"FullURL":     utils.SiteURL() + "/nodes",
	})
}
