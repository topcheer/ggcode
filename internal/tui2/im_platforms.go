package tui2

import (
	"fmt"
	"strings"
)

// imFieldSpec describes one platform-specific IM configuration field.
type imFieldSpec struct {
	Key         string
	Label       string
	Placeholder string
	Hint        string
	Secret      bool
	Required    bool
	Validate    func(string) error
}

// imPlatformSpec is a platform-specific setup recipe. Fields map directly to
// the keys the runtime adapter expects in IMAdapterConfig.Extra.
type imPlatformSpec struct {
	ID      string
	Title   string
	Summary string
	Setup   string
	Fields  []imFieldSpec
}

func requiredToken(key, label, placeholder string) imFieldSpec {
	return imFieldSpec{Key: key, Label: label, Placeholder: placeholder, Secret: true, Required: true}
}

func requiredText(key, label, placeholder string) imFieldSpec {
	return imFieldSpec{Key: key, Label: label, Placeholder: placeholder, Required: true}
}

var imPlatformSpecs = []imPlatformSpec{
	{
		ID: "slack", Title: "Slack", Summary: "Socket Mode bot + app token",
		Setup: "Create a Slack app, enable Socket Mode, then paste the bot token (xoxb-) and app-level token (xapp-).",
		Fields: []imFieldSpec{
			{Key: "bot_token", Label: "Bot Token", Placeholder: "xoxb-…", Secret: true, Required: true, Validate: prefixValidator("xoxb-", "bot token")},
			{Key: "app_token", Label: "App Token", Placeholder: "xapp-…", Secret: true, Required: true, Validate: prefixValidator("xapp-", "app token")},
		},
	},
	{
		ID: "telegram", Title: "Telegram", Summary: "Bot API token",
		Setup: "Create a bot with @BotFather, then paste the bot token.",
		Fields: []imFieldSpec{
			{Key: "bot_token", Label: "Bot Token", Placeholder: "123456:ABC…", Secret: true, Required: true, Validate: telegramTokenValidator},
		},
	},
	{
		ID: "discord", Title: "Discord", Summary: "Bot token",
		Setup: "Create an application and bot in the Discord developer portal, then paste the bot token.",
		Fields: []imFieldSpec{
			requiredToken("token", "Bot Token", "discord bot token"),
		},
	},
	{
		ID: "feishu", Title: "Feishu / Lark", Summary: "App ID + App Secret",
		Setup: "Create a Feishu app and enable the bot capability, then paste the App ID and App Secret.",
		Fields: []imFieldSpec{
			requiredText("app_id", "App ID", "cli_…"),
			requiredToken("app_secret", "App Secret", "app secret"),
		},
	},
	{
		ID: "dingtalk", Title: "DingTalk", Summary: "App Key + App Secret",
		Setup: "Create a DingTalk robot application, then paste the App Key and App Secret.",
		Fields: []imFieldSpec{
			requiredText("app_key", "App Key", "ding…"),
			requiredToken("app_secret", "App Secret", "app secret"),
		},
	},
	{
		ID: "wecom", Title: "WeCom", Summary: "Bot ID + Secret",
		Setup: "Create a WeCom bot, then paste the Bot ID and Secret.",
		Fields: []imFieldSpec{
			requiredText("bot_id", "Bot ID", "bot id"),
			requiredToken("secret", "Secret", "secret"),
		},
	},
	{
		ID: "wechat", Title: "WeChat", Summary: "iLink bot token",
		Setup: "Create a WeChat iLink bot, then paste the bot token.",
		Fields: []imFieldSpec{
			requiredToken("bot_token", "Bot Token", "bot token"),
		},
	},
	{
		// Name-only: the login QR comes from the running adapter once it is
		// paired (legacy whatsapp panel, S4#14); both extras are optional.
		ID: "whatsapp", Title: "WhatsApp", Summary: "Link-device QR",
		Setup: "Create it with a name only, then scan the QR with WhatsApp: Settings > Linked devices > Link a device.",
		Fields: []imFieldSpec{
			{Key: "store_dir", Label: "Store dir (optional)", Placeholder: "~/.ggcode/credentials/whatsapp/<name>"},
			{Key: "proxy", Label: "Proxy (optional)", Placeholder: "socks5://…"},
		},
	},
	{
		ID: "matrix", Title: "Matrix", Summary: "Homeserver + access token",
		Setup: "Create a Matrix account/bot, then paste the homeserver URL and access token.",
		Fields: []imFieldSpec{
			requiredText("homeserver", "Homeserver URL", "https://matrix.org"),
			requiredToken("access_token", "Access Token", "access token"),
		},
	},
	{
		ID: "irc", Title: "IRC", Summary: "Host + nick + channels",
		Setup: "Enter the IRC host, bot nick and comma-separated channels.",
		Fields: []imFieldSpec{
			requiredText("host", "Host", "irc.libera.chat:6697"),
			requiredText("nick", "Nick", "ggcode-bot"),
			requiredText("channels", "Channels", "#ggcode,#dev"),
		},
	},
	{
		ID: "mattermost", Title: "Mattermost", Summary: "Server URL + token",
		Setup: "Create a Mattermost bot account, then paste the server URL and token.",
		Fields: []imFieldSpec{
			requiredText("url", "Server URL", "https://mattermost.example.com"),
			requiredToken("token", "Token", "token"),
		},
	},
	{
		ID: "twitch", Title: "Twitch", Summary: "Token + nick + channels",
		Setup: "Create a Twitch bot token, then enter the nick and channels.",
		Fields: []imFieldSpec{
			requiredToken("token", "Token", "oauth:…"),
			requiredText("nick", "Nick", "ggcode-bot"),
			requiredText("channels", "Channels", "#channel"),
		},
	},
	{
		ID: "nostr", Title: "Nostr", Summary: "Private key + relays",
		Setup: "Leave the private key blank to generate one (the nsec is shown once after saving) or paste your own; relays default to a public trio when left blank.",
		Fields: []imFieldSpec{
			{Key: "private_key", Label: "Private Key (optional)", Placeholder: "leave blank to generate", Secret: true},
			{Key: "relays", Label: "Relays (optional)", Placeholder: "wss://relay.example.com,wss://…"},
		},
	},
	{
		ID: "signal", Title: "Signal", Summary: "Signal API base URL + account",
		Setup: "Enter the signal-api base URL and account.",
		Fields: []imFieldSpec{
			requiredText("base_url", "Base URL", "http://127.0.0.1:8080"),
			requiredText("account", "Account", "+15551234567"),
		},
	},
	{
		ID: "qq", Title: "QQ", Summary: "App ID + App Secret",
		Setup: "Create a QQ bot application, then paste the App ID and App Secret.",
		Fields: []imFieldSpec{
			requiredText("appid", "App ID", "app id"),
			requiredToken("appsecret", "App Secret", "app secret"),
		},
	},
	{
		ID: "custom", Title: "Other / custom", Summary: "Advanced adapter fields",
		Setup: "Use the keys expected by your adapter's Extra configuration.",
		Fields: []imFieldSpec{
			{Key: "command", Label: "Command", Placeholder: "adapter command"},
			{Key: "url", Label: "URL", Placeholder: "https://…"},
			{Key: "args", Label: "Arguments", Placeholder: "space separated"},
			{Key: "env", Label: "Environment (KEY=VALUE per line)", Placeholder: "API_KEY=…"},
		},
	},
}

func imPlatformByID(id string) (imPlatformSpec, bool) {
	id = strings.ToLower(strings.TrimSpace(id))
	for _, spec := range imPlatformSpecs {
		if spec.ID == id {
			return spec, true
		}
	}
	return imPlatformSpec{}, false
}

func imPlatformByTitle(title string) (imPlatformSpec, bool) {
	title = strings.ToLower(strings.TrimSpace(title))
	for _, spec := range imPlatformSpecs {
		if strings.EqualFold(spec.Title, title) || spec.ID == title {
			return spec, true
		}
	}
	return imPlatformSpec{}, false
}

func prefixValidator(prefix, label string) func(string) error {
	return func(v string) error {
		if !strings.HasPrefix(strings.TrimSpace(v), prefix) {
			return fmt.Errorf("%s must start with %s", label, prefix)
		}
		return nil
	}
}

func telegramTokenValidator(v string) error {
	v = strings.TrimSpace(v)
	if !strings.Contains(v, ":") {
		return fmt.Errorf("Telegram bot token must look like 123456:ABC")
	}
	return nil
}
