package models

import "time"

// NodeGroup 线路分组（类似机场的节点分组）：用于把节点归到 专线 / VIP / 普通线路 等分组，
// 管理端节点列表、专线节点列表都支持按分组筛选。
// Type 取值：special（专线）、normal（普通线路）、vip（VIP 线路）。
type NodeGroup struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	Name      string    `gorm:"type:varchar(100);not null" json:"name"`
	Type      string    `gorm:"type:varchar(20);default:normal;index" json:"type"`
	Sort      int       `gorm:"default:0;index" json:"sort"`
	CreatedAt time.Time `gorm:"autoCreateTime" json:"created_at"`
	UpdatedAt time.Time `gorm:"autoUpdateTime" json:"updated_at"`
}

func (NodeGroup) TableName() string {
	return "node_groups"
}
