package feishu

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/kxn/codex-remote-feishu/internal/config"
)

// Explicit opt-in only: this sends one final-reply card to the named test chat.
func TestFinalMathLiveCard(t *testing.T) {
	chat, app := os.Getenv("CODEX_FEISHU_MATH_LIVE_CHAT"), os.Getenv("CODEX_FEISHU_MATH_LIVE_APP")
	if chat == "" || app == "" {
		t.Skip("requires explicit live chat and app")
	}
	loaded, err := config.LoadAppConfig()
	if err != nil {
		t.Fatal(err)
	}
	var gateway *LiveGateway
	for _, candidate := range loaded.Config.Feishu.Apps {
		if candidate.ID == app {
			gateway = NewLiveGateway(LiveGatewayConfig{GatewayID: candidate.ID, AppID: candidate.AppID, AppSecret: candidate.AppSecret})
			break
		}
	}
	if gateway == nil {
		t.Fatal("test app not configured")
	}
	body := "Inline equation: $E=mc^2$.\n\nCAGR:\n\\[CAGR=\\left(\\frac{Final\\ Value}{Initial\\ Value}\\right)^{1/Years}-1\\]\n\nPortfolio weights:\n\\[w_i=\\frac{1+0.5s_i}{1+\\sum_{j=1}^{6}(1+0.5s_j)}\\]"
	ops := projectFinalReplyCards(app, "", chat, "", "LaTeX rendering check", "", body, nil)
	ops[0].CardUpdateMulti = true
	if message := os.Getenv("CODEX_FEISHU_MATH_LIVE_MESSAGE"); message != "" {
		ops[0].Kind = OperationUpdateCard
		ops[0].MessageID = message
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := gateway.Apply(ctx, ops); err != nil {
		t.Fatal(err)
	}
	if len(ops[0].finalMathImages) != 3 {
		t.Fatal("not all equations rendered and uploaded")
	}
	t.Logf("sent test card: %s", ops[0].MessageID)
}
