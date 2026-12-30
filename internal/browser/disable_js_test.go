package browser

import (
	"context"
	"strings"
	"testing"
)

func TestDisableInteractJSOptOut(t *testing.T) {
	r := NewRenderer("", nil, "EdgeFetch-Test", 1, nil)
	if r.disableInteractJS.Load() {
		t.Fatal("expected executeJavascript enabled by default")
	}
	r.SetDisableInteractJS(true)
	if !r.disableInteractJS.Load() {
		t.Fatal("expected SetDisableInteractJS(true) to disable executeJavascript")
	}
	st := &actionStep{r: r, act: InteractAction{Type: "executeJavascript", Script: "1+1"}}
	err := st.executeJavascript(context.Background())
	if err == nil || !strings.Contains(err.Error(), "EDGEFETCH_DISABLE_INTERACT_JS") {
		t.Fatalf("expected EDGEFETCH_DISABLE_INTERACT_JS refusal, got %v", err)
	}
	r.SetDisableInteractJS(false)
	if r.disableInteractJS.Load() {
		t.Fatal("expected SetDisableInteractJS(false) to re-enable executeJavascript")
	}
}

func TestDisableInteractJSFromEnvCannotBeCleared(t *testing.T) {
	t.Setenv("EDGEFETCH_DISABLE_INTERACT_JS", "1")
	r := NewRenderer("", nil, "EdgeFetch-Test", 1, nil)
	if !r.disableInteractJS.Load() {
		t.Fatal("expected NewRenderer to initialize disableInteractJS=true from EDGEFETCH_DISABLE_INTERACT_JS")
	}
	r.SetDisableInteractJS(false)
	if !r.disableInteractJS.Load() {
		t.Fatal("expected SetDisableInteractJS(false) to keep disableInteractJS=true while env var is set")
	}
	st := &actionStep{r: r, act: InteractAction{Type: "executeJavascript", Script: "1+1"}}
	if err := st.executeJavascript(context.Background()); err == nil || !strings.Contains(err.Error(), "EDGEFETCH_DISABLE_INTERACT_JS") {
		t.Fatalf("expected EDGEFETCH_DISABLE_INTERACT_JS refusal, got %v", err)
	}
}

func TestDisableInteractJSFromCrawlerAliasEnv(t *testing.T) {
	t.Setenv("EDGEFETCH_DISABLE_INTERACT_JS", "")
	t.Setenv("CRAWLER_DISABLE_INTERACT_JS", "true")
	r := NewRenderer("", nil, "EdgeFetch-Test", 1, nil)
	if !r.disableInteractJS.Load() {
		t.Fatal("expected NewRenderer to initialize disableInteractJS=true from CRAWLER_DISABLE_INTERACT_JS")
	}
}
