package server

// TunnelConfig is how hxoad exposes the agent API. The Cloudflare API token
// used for automatic setup is never stored; only the resulting tunnel token.
type TunnelConfig struct {
	Mode     string `json:"mode"`               // off | quick | token | ngrok | tailscale | custom
	Token    string `json:"token,omitempty"`    // cloudflared tunnel run token
	Hostname string `json:"hostname,omitempty"` // public hostname for token mode
	TunnelID string `json:"tunnel_id,omitempty"`
	Protocol string `json:"protocol,omitempty"` // cloudflared transport: "" picks for the network, http2 or quic forces it

	NgrokToken  string `json:"ngrok_token,omitempty"`
	NgrokDomain string `json:"ngrok_domain,omitempty"` // the account's free static domain; "" gets a random one

	Command   string `json:"command,omitempty"`    // custom: shell command that keeps a tunnel open to the agent
	CustomURL string `json:"custom_url,omitempty"` // custom: fixed public URL; "" reads it from the output
	URLMatch  string `json:"url_match,omitempty"`  // custom: regexp picking the URL out of the output
}

// tunnelModes are the modes a user can pick in the panel.
var tunnelModes = []string{"off", "quick", "token", "ngrok", "tailscale", "custom"}

// configured says whether cfg has what mode needs to start.
func (cfg TunnelConfig) configured(mode string) string {
	switch mode {
	case "token":
		if cfg.Token == "" {
			return "还没有隧道 token"
		}
	case "ngrok":
		if cfg.NgrokToken == "" {
			return "还没有 ngrok authtoken"
		}
	case "custom":
		if cfg.Command == "" {
			return "还没有填自定义命令"
		}
	}
	return ""
}
