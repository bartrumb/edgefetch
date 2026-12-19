package browser

import (
	"context"
	"fmt"
	"strings"
)

type cdpKeySpec struct {
	key  string
	code string
	text string
	vk   int
}

func resolveCDPKeySpec(raw string) cdpKeySpec {
	if raw == " " {
		return cdpKeySpec{key: " ", code: "Space", text: " ", vk: 32}
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return cdpKeySpec{key: "Enter", code: "Enter", text: "\r", vk: 13}
	}
	switch strings.ToLower(trimmed) {
	case "enter", "return", "numpadenter":
		return cdpKeySpec{key: "Enter", code: "Enter", text: "\r", vk: 13}
	case "tab":
		return cdpKeySpec{key: "Tab", code: "Tab", vk: 9}
	case "escape", "esc":
		return cdpKeySpec{key: "Escape", code: "Escape", vk: 27}
	case "backspace":
		return cdpKeySpec{key: "Backspace", code: "Backspace", vk: 8}
	case "delete":
		return cdpKeySpec{key: "Delete", code: "Delete", vk: 46}
	case "space", "spacebar":
		return cdpKeySpec{key: " ", code: "Space", text: " ", vk: 32}
	case "arrowdown":
		return cdpKeySpec{key: "ArrowDown", code: "ArrowDown", vk: 40}
	case "arrowup":
		return cdpKeySpec{key: "ArrowUp", code: "ArrowUp", vk: 38}
	case "arrowleft":
		return cdpKeySpec{key: "ArrowLeft", code: "ArrowLeft", vk: 37}
	case "arrowright":
		return cdpKeySpec{key: "ArrowRight", code: "ArrowRight", vk: 39}
	case "home":
		return cdpKeySpec{key: "Home", code: "Home", vk: 36}
	case "end":
		return cdpKeySpec{key: "End", code: "End", vk: 35}
	case "pageup":
		return cdpKeySpec{key: "PageUp", code: "PageUp", vk: 33}
	case "pagedown":
		return cdpKeySpec{key: "PageDown", code: "PageDown", vk: 34}
	}
	if len(trimmed) == 1 && trimmed[0] >= 0x20 && trimmed[0] <= 0x7e {
		ch := trimmed[0]
		switch {
		case ch >= 'a' && ch <= 'z':
			upper := ch - 'a' + 'A'
			return cdpKeySpec{key: trimmed, code: "Key" + string(upper), text: trimmed, vk: int(upper)}
		case ch >= 'A' && ch <= 'Z':
			return cdpKeySpec{key: trimmed, code: "Key" + trimmed, text: trimmed, vk: int(ch)}
		case ch >= '0' && ch <= '9':
			return cdpKeySpec{key: trimmed, code: "Digit" + trimmed, text: trimmed, vk: int(ch)}
		default:
			return cdpKeySpec{key: trimmed, code: trimmed, text: trimmed, vk: int(ch)}
		}
	}
	return cdpKeySpec{key: trimmed, code: trimmed}
}

// watchEnterScript records whether the page handles Enter itself and where it was before the key press.
const watchEnterScript = `(() => {
	window.__efEnterDefaultPrevented = false;
	window.__efEnterBeforeHref = String(location.href || "");
	const mark = (e) => { if (e && e.defaultPrevented) window.__efEnterDefaultPrevented = true; };
	window.addEventListener("keydown", mark, { once: true });
	window.addEventListener("keypress", mark, { once: true });
	return "ok";
})()`

// submitOnEnterScript submits the focused control's form, unless the page has already reacted to Enter.
const submitOnEnterScript = `(() => {
	if (window.__efEnterDefaultPrevented) return "prevented";
	if (window.__efEnterBeforeHref && String(location.href || "") !== window.__efEnterBeforeHref) return "navigating";
	const el = document.activeElement;
	if (!el || !el.tagName) return "no_active";
	const tag = el.tagName.toUpperCase();
	if (tag !== "INPUT" && tag !== "SELECT" && tag !== "BUTTON") return "not_control";
	if (tag === "BUTTON" && el.type && el.type.toLowerCase() !== "submit") return "non_submit_btn";
	if (tag === "INPUT") {
		const it = (el.type || "text").toLowerCase();
		if (it === "button" || it === "reset" || it === "checkbox" || it === "radio" || it === "file") return "non_submit_input";
	}
	const form = el.form || (el.closest ? el.closest("form") : null);
	if (!form) return "no_form";
	if (typeof form.requestSubmit === "function") {
		form.requestSubmit();
	} else {
		form.submit();
	}
	return "submitted";
})()`

func (st *actionStep) press(ctx context.Context) error {
	spec := resolveCDPKeySpec(st.act.Key)
	isEnter := spec.key == "Enter"
	tracker := newActionNavTracker(st.sess)
	checked := 0
	if st.act.Ref > 0 {
		tgt, err := st.refTarget(ctx)
		if err != nil {
			return err
		}
		_ = st.onElement(ctx, tgt, focusElementFn)
	} else if strings.TrimSpace(st.act.Selector) != "" {
		_, _ = st.eval(ctx, fmt.Sprintf(`(() => { document.querySelector(%s)?.focus(); return "ok"; })()`, jsString(st.act.Selector)))
	}
	if isEnter && ctx.Err() == nil {
		_, _ = st.eval(ctx, watchEnterScript)
	}
	st.dispatchKey(ctx, spec)

	watch := actionNavWatchWindow
	if isEnter && st.events != nil {
		firstSlice := min(enterSubmitFallbackDelay, watch)
		if err := st.r.watchActionEventsWindow(ctx, st.cdp, st.sess, st.events, tracker, &checked, firstSlice); err != nil {
			return err
		}
		watch -= firstSlice
		if !tracker.navStarted && !tracker.sameDocNav && ctx.Err() == nil {
			_, _ = st.eval(ctx, submitOnEnterScript)
		}
	}
	if watch > 0 {
		if err := st.r.watchActionEventsWindow(ctx, st.cdp, st.sess, st.events, tracker, &checked, watch); err != nil {
			return err
		}
	}
	return st.r.finishActionNavigationIfStarted(ctx, st.cdp, st.sess, st.events, tracker, &checked)
}

// dispatchKey sends the key's down, character and up events.
func (st *actionStep) dispatchKey(ctx context.Context, spec cdpKeySpec) {
	send := func(params map[string]any) {
		_ = st.cdp.call(ctx, st.sess.cdpSessionID, "Input.dispatchKeyEvent", params, nil)
	}
	if spec.text == "" {
		send(spec.event("keyDown"))
	} else {
		send(spec.event("rawKeyDown"))
		char := spec.event("char")
		char["text"] = spec.text
		char["unmodifiedText"] = spec.text
		send(char)
	}
	send(spec.event("keyUp"))
}

// event returns the Input.dispatchKeyEvent parameters of one event of the key.
func (spec cdpKeySpec) event(kind string) map[string]any {
	params := map[string]any{"type": kind, "key": spec.key}
	if spec.code != "" {
		params["code"] = spec.code
	}
	if spec.vk > 0 {
		params["windowsVirtualKeyCode"] = spec.vk
		params["nativeVirtualKeyCode"] = spec.vk
	}
	return params
}
