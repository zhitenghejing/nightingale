package models

// Platform20Retry stores only the allowlisted wire event, never the site token.
// The primary key makes repeated registrations by an alert engine idempotent.
type Platform20Retry struct {
	DeliveryKey  string `gorm:"primaryKey;type:varchar(64)"`
	TargetHash   string `gorm:"type:varchar(64);not null"`
	ChannelID    int64  `gorm:"not null"`
	NotifyRuleID int64  `gorm:"not null"`
	SubID        int64  `gorm:"not null"`
	Payload      string `gorm:"not null"`
	Attempts     int    `gorm:"not null"`
	NextAttempt  int64  `gorm:"not null;index:idx_platform20_due"`
	CreatedAt    int64  `gorm:"not null"`
}

func (*Platform20Retry) TableName() string { return "platform20_retry" }
