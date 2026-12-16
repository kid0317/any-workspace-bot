package domain

// Nil override means inherit the App. Pointer fields distinguish omission from
// an explicit empty runtime default. No credentials are stored here.
type ChannelAgentProfile struct {
	Alias       string  `json:"alias"`
	Model       *string `json:"model,omitempty"`
	Effort      *string `json:"effort,omitempty"`
	ToolCatalog *string `json:"tool_catalog,omitempty"`
}
type ChannelProfile struct {
	AppID     string               `json:"app_id"`
	ChannelID string               `json:"channel_id"`
	Override  *ChannelAgentProfile `json:"override"`
	Version   uint64               `json:"version"`
}
