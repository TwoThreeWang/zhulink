package handlers

import (
	"net/http"
	"strings"
	"zhulink/internal/db"
	"zhulink/internal/models"

	"github.com/gin-gonic/gin"
)

type NodeHandler struct{}

func NewNodeHandler() *NodeHandler {
	return &NodeHandler{}
}

// ListNodes 展示所有节点列表
func (h *NodeHandler) ListNodes(c *gin.Context) {
	var nodes []models.Node
	db.DB.Order("id ASC").Find(&nodes)

	names := make([]string, len(nodes))
	for i, n := range nodes {
		names[i] = n.Name
	}

	Render(c, http.StatusOK, "node/list.html", gin.H{
		"Nodes":       nodes,
		"Title":       "节点",
		"Active":      "nodes",
		"Description": "ZhuLink 竹林的全部讨论节点：" + strings.Join(names, "、") + "。按兴趣找到你关心的话题。",
		"FullURL":     getSiteURL() + "/nodes",
	})
}
