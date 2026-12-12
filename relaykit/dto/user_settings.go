package dto

type UserChannelPriorityRule struct {
	ChannelIDs []int `json:"channel_ids"`      // 按优先级从高到低排列的渠道 ID 列表
	Strict     bool  `json:"strict,omitempty"` // 为 true 时严格只走列表中的渠道，不回落到同分组其他渠道
}

type UserSetting struct {
	NotifyType                       string                                        `json:"notify_type,omitempty"`                          // QuotaWarningType 额度预警类型
	QuotaWarningThreshold            float64                                       `json:"quota_warning_threshold,omitempty"`              // QuotaWarningThreshold 额度预警阈值
	QuotaWarningEnabled              *bool                                         `json:"quota_warning_enabled,omitempty"`                // 是否接收余额不足提醒，未设置时接收
	WebhookUrl                       string                                        `json:"webhook_url,omitempty"`                          // WebhookUrl webhook地址
	WebhookSecret                    string                                        `json:"webhook_secret,omitempty"`                       // WebhookSecret webhook密钥
	NotificationEmail                string                                        `json:"notification_email,omitempty"`                   // NotificationEmail 通知邮箱地址
	BarkUrl                          string                                        `json:"bark_url,omitempty"`                             // BarkUrl Bark推送URL
	GotifyUrl                        string                                        `json:"gotify_url,omitempty"`                           // GotifyUrl Gotify服务器地址
	GotifyToken                      string                                        `json:"gotify_token,omitempty"`                         // GotifyToken Gotify应用令牌
	GotifyPriority                   int                                           `json:"gotify_priority"`                                // GotifyPriority Gotify消息优先级
	UpstreamModelUpdateNotifyEnabled bool                                          `json:"upstream_model_update_notify_enabled,omitempty"` // 是否接收上游模型更新定时检测通知（仅管理员）
	ChannelNotifyEnabled             *bool                                         `json:"channel_notify_enabled,omitempty"`               // 是否接收渠道通知（仅管理员），未设置时 root 接收、其他管理员不接收
	AcceptUnsetRatioModel            bool                                          `json:"accept_unset_model_ratio_model,omitempty"`       // AcceptUnsetRatioModel 是否接受未设置价格的模型
	RecordIpLog                      bool                                          `json:"record_ip_log,omitempty"`                        // 是否记录请求和错误日志IP
	SidebarModules                   string                                        `json:"sidebar_modules,omitempty"`                      // SidebarModules 左侧边栏模块配置
	BillingPreference                string                                        `json:"billing_preference,omitempty"`                   // BillingPreference 扣费策略（订阅/钱包）
	Language                         string                                        `json:"language,omitempty"`                             // Language 用户语言偏好 (zh, en)
	ModelRatios                      map[string]float64                            `json:"model_ratios,omitempty"`                         // ModelRatios 旧版用户专属模型倍率（兼容，等效于 "*" 全部分组）
	GroupModelRatios                 map[string]map[string]float64                 `json:"group_model_ratios,omitempty"`                   // GroupModelRatios 用户专属分组模型倍率（仅 root 可配置，group -> model/wildcard -> ratio，"*" 表示全部分组）
	ChannelPriorities                map[string]map[string]UserChannelPriorityRule `json:"channel_priorities,omitempty"`                   // ChannelPriorities 用户专属分组模型渠道优先级（仅 root 可配置，group -> model/wildcard -> rule，"*" 表示全部分组）
}

var (
	NotifyTypeEmail   = "email"   // Email 邮件
	NotifyTypeWebhook = "webhook" // Webhook
	NotifyTypeBark    = "bark"    // Bark 推送
	NotifyTypeGotify  = "gotify"  // Gotify 推送
)
