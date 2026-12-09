package web

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/chorong-sh/chorong/decide"
)

func TestStaticAssets(t *testing.T) {
	h := tokenHandler(t)
	for _, tc := range []struct{ path, ctype string }{
		{"/", "text/html"},
		{"/manifest.webmanifest", "application/manifest+json"},
		{"/sw.js", "text/javascript"},
		{"/static/app.js", "text/javascript"},
		{"/static/store.js", "text/javascript"},
		{"/static/api.js", "text/javascript"},
		{"/static/dom.js", "text/javascript"},
		{"/static/icons.js", "text/javascript"},
		{"/static/keymap.js", "text/javascript"},
		{"/static/help_sheet.js", "text/javascript"},
		{"/static/inbox_model.js", "text/javascript"},
		{"/static/inbox_view.js", "text/javascript"},
		{"/static/swipe.js", "text/javascript"},
		{"/static/snooze_sheet.js", "text/javascript"},
		{"/static/text_render.js", "text/javascript"},
		{"/static/thread_model.js", "text/javascript"},
		{"/static/draft_sync.js", "text/javascript"},
		{"/static/sheet.js", "text/javascript"},
		{"/static/flag_sheet.js", "text/javascript"},
		{"/static/handoff_sheet.js", "text/javascript"},
		{"/static/thread_view.js", "text/javascript"},
		{"/static/ui_model.js", "text/javascript"},
		{"/static/ui_view.js", "text/javascript"},
		{"/static/lightbox.js", "text/javascript"},
		{"/static/attach_model.js", "text/javascript"},
		{"/static/attach_view.js", "text/javascript"},
		{"/static/compose_model.js", "text/javascript"},
		{"/static/compose_view.js", "text/javascript"},
		{"/static/status_model.js", "text/javascript"},
		{"/static/status_view.js", "text/javascript"},
		{"/static/panel_view.js", "text/javascript"},
		{"/static/asks_model.js", "text/javascript"},
		{"/static/asks_view.js", "text/javascript"},
		{"/static/contacts_model.js", "text/javascript"},
		{"/static/contacts_view.js", "text/javascript"},
		{"/static/push_model.js", "text/javascript"},
		{"/static/settings_view.js", "text/javascript"},
		{"/static/more_menu.js", "text/javascript"},
		{"/static/layout_model.js", "text/javascript"},
		{"/static/layout_view.js", "text/javascript"},
		{"/static/auto_archive.js", "text/javascript"},
		{"/static/styles.css", "text/css"},
		{"/static/icons/icon.svg", "image/svg+xml"},
	} {
		// The shell is public even when the API needs a token.
		w := do(h, req{method: "GET", path: tc.path})
		if w.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", tc.path, w.Code)
			continue
		}
		if got := w.Header().Get("Content-Type"); !strings.HasPrefix(got, tc.ctype) {
			t.Errorf("GET %s Content-Type = %q, want %q", tc.path, got, tc.ctype)
		}
		if w.Header().Get("Content-Security-Policy") == "" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("GET %s lacks security headers", tc.path)
		}
	}
}

func TestStaticNotFoundAndMethods(t *testing.T) {
	h := tokenHandler(t)
	if w := do(h, req{method: "GET", path: "/static/nope.js"}); w.Code != http.StatusNotFound {
		t.Errorf("missing asset = %d, want 404", w.Code)
	}
	if w := do(h, req{method: "GET", path: "/static/../server.go"}); w.Code == http.StatusOK {
		t.Errorf("path traversal served a file")
	}
	// Listing the directory would leak the file set; only files serve.
	if w := do(h, req{method: "GET", path: "/static/"}); w.Code == http.StatusOK && strings.Contains(w.Body.String(), "app.js") {
		t.Errorf("directory listing served")
	}
	// The API stays closed while the shell is open.
	if w := do(h, req{method: "GET", path: "/api/v1/snapshot"}); w.Code != http.StatusUnauthorized {
		t.Errorf("unauthenticated snapshot = %d, want 401", w.Code)
	}
}

func TestManifest(t *testing.T) {
	h := tokenHandler(t)
	w := do(h, req{method: "GET", path: "/manifest.webmanifest"})
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("manifest is not JSON: %v", err)
	}
	for k, want := range map[string]string{
		"name": "decide inbox", "short_name": "decide", "start_url": "/", "scope": "/", "display": "standalone",
	} {
		if got, _ := m[k].(string); got != want {
			t.Errorf("manifest %s = %q, want %q", k, got, want)
		}
	}
	for _, k := range []string{"theme_color", "background_color"} {
		if got, _ := m[k].(string); got == "" {
			t.Errorf("manifest %s is empty", k)
		}
	}
	icons, _ := m["icons"].([]any)
	if len(icons) == 0 {
		t.Fatal("manifest has no icons")
	}
	for _, i := range icons {
		src, _ := i.(map[string]any)["src"].(string)
		if r := do(h, req{method: "GET", path: src}); r.Code != http.StatusOK {
			t.Errorf("icon %s = %d", src, r.Code)
		}
	}
}

func TestServiceWorker(t *testing.T) {
	w := do(tokenHandler(t), req{method: "GET", path: "/sw.js"})
	if got := w.Header().Get("Cache-Control"); got != "no-cache" {
		t.Errorf("sw.js Cache-Control = %q, want no-cache", got)
	}
	if got := w.Header().Get("Service-Worker-Allowed"); got != "/" {
		t.Errorf("Service-Worker-Allowed = %q, want /", got)
	}
	body := w.Body.String()
	if strings.Contains(body, "__BUILD__") {
		t.Error("build hash placeholder not replaced")
	}
	if !strings.Contains(body, "url.pathname.startsWith('/api/')") {
		t.Error("service worker does not bypass /api/")
	}
	for _, bad := range []string{"cache.put", "cache.add(", "/api/v1/events'"} {
		if strings.Contains(body, bad) {
			t.Errorf("service worker contains %q", bad)
		}
	}
	// A different build must change the worker so phones refresh.
	if buildID() == "" || !strings.Contains(body, buildID()) {
		t.Errorf("sw.js lacks build id %q", buildID())
	}
}

func TestShellHasNoInlineCode(t *testing.T) {
	body := do(tokenHandler(t), req{method: "GET", path: "/"}).Body.String()
	for _, bad := range []string{"<style", "http://", "https://", " onclick=", "javascript:"} {
		if strings.Contains(body, bad) {
			t.Errorf("index.html contains %q, which the CSP or offline use forbids", bad)
		}
	}
	for i := 0; ; {
		j := strings.Index(body[i:], "<script")
		if j < 0 {
			break
		}
		tag := body[i+j : i+j+strings.Index(body[i+j:], ">")]
		if !strings.Contains(tag, " src=") {
			t.Errorf("inline script: %s", tag)
		}
		i += j + 1
	}
}

func TestShellOpenWithoutAuth(t *testing.T) {
	h := newHandler(t, decide.Config{}, nil)
	if w := do(h, req{method: "GET", path: "/"}); w.Code != http.StatusOK {
		t.Errorf("GET / = %d", w.Code)
	}
}

// A theme picked in Settings must win over the OS scheme for native form
// controls too, or a textarea under a light theme on a dark OS keeps the dark
// default text color and its text is white on white.
func TestForcedThemeStylesFormControls(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		"button, input, select, textarea { font: inherit; color: inherit; }",
		`:root[data-theme="light"] { color-scheme: light; }`,
		`:root[data-theme="dark"] {` + "\n  color-scheme: dark;",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
}

// A Chart in a message is the thing being reported, not a dashboard
// sparkline, so it grows with the column instead of staying 4rem tall.
func TestMessageChartsGrowWithTheColumn(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		".ui-chart .chart-svg { max-width: none; height: auto; }",
		".ui-chart .chart-svg * { vector-effect: non-scaling-stroke; }",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
}

// Hidden row buttons must not hold their width, or the owner and question
// are cut short on every row with a mouse.
func TestRowActionsOverlayOnHoverDevices(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		"  .row-actions { position: absolute;",
		".row-top .id { font-size: .8rem; color: var(--muted); white-space: nowrap; }",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
}

// A floating compose button sits on top of the reply box's right end on
// desktop, so compose lives in the top bar instead.
func TestComposeIsInTheTopBar(t *testing.T) {
	body := do(tokenHandler(t), req{method: "GET", path: "/"}).Body.String()
	head := body[strings.Index(body, `<header class="topbar">`):strings.Index(body, "</header>")]
	if !strings.Contains(head, `<a class="icon-btn" href="#/compose" aria-label="Compose" data-icon="plus"></a>`) {
		t.Errorf("top bar has no compose link:\n%s", head)
	}
	if strings.Contains(body, `class="fab"`) {
		t.Error("index.html still has the floating compose button")
	}
}

// The pane's bottom padding below a sticky reply box lets messages scroll
// through underneath it, so the box looks cut off: the reply box sits on the
// pane's bottom edge as a full-width footer and carries its own padding. It
// draws no card: the box floats on the pane over a fade of the page color,
// so text scrolling under it does not read through. Its focused field gets a
// soft ring, not the heavy default outline.
func TestReplyBoxSitsOnThePaneBottom(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, banned := range []string{`[data-skin="air"] .reply { border-radius`, `[data-skin="air"] dialog.sheet, [data-skin="air"] .reply {`} {
		if strings.Contains(css, banned) {
			t.Errorf("the reply bar must draw no card, found %q", banned)
		}
	}
	if line := css[strings.Index(css, ".reply { position: sticky;"):]; strings.Contains(line[:strings.Index(line, "\n")], "background") || strings.Contains(line[:strings.Index(line, "\n")], "border-top") {
		t.Errorf("the reply bar must have no background or top border: %s", line[:strings.Index(line, "\n")])
	}
	for _, want := range []string{
		"\n.detail:has(.reply) { padding-bottom: 0; }",
		".reply { position: sticky; bottom: calc(var(--nav-h) + env(safe-area-inset-bottom, 0px)); margin: 0 -1rem; padding: .5rem 1rem;",
		"  .reply { bottom: 0; padding-bottom: 1rem; }",
		`[data-skin="air"] .reply { padding: var(--bar-inset); }`,
		`.reply::before { content: ""; position: absolute; inset: -.75rem 0 0; z-index: -1; pointer-events: none; background: color-mix(in srgb, var(--bg) 70%, transparent);`,
		`-webkit-mask-image: linear-gradient(transparent, #000 60%); mask-image: linear-gradient(transparent, #000 60%); }`,
		`:root[data-skin="air"] .reply :is(textarea.reply-text, button.reply-archive) { background: linear-gradient(var(--well), var(--well)), var(--bg); }`,
		`.reply-banners { display: grid; gap: .5rem; }`,
		`.reply-banners > p { margin: 0; }`,
		`.reply-banners:empty { display: none; }`,
		".reply-text:focus-visible { outline: none; border-color: color-mix(in srgb, var(--text) 35%, transparent); box-shadow: 0 0 0 .1875rem color-mix(in srgb, var(--accent) 14%, transparent); }",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
}

// The installed app's title bar follows the page background in both OS
// schemes instead of a fixed blue.
func TestThemeColorFollowsThePage(t *testing.T) {
	h := tokenHandler(t)
	page := do(h, req{method: "GET", path: "/"}).Body.String()
	for _, want := range []string{
		`<meta name="theme-color" media="(prefers-color-scheme: light)" content="#ffffff">`,
		`<meta name="theme-color" media="(prefers-color-scheme: dark)" content="#0d1117">`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("index.html is missing %q", want)
		}
	}
	manifest := do(h, req{method: "GET", path: "/manifest.webmanifest"}).Body.String()
	for _, s := range []string{page, manifest} {
		if strings.Contains(s, "#1f6feb") {
			t.Error("the blue theme color is still set")
		}
	}
}

// Confirmations are a centered dialog with compact, right-aligned buttons
// on desktop and stay a bottom sheet on a phone; nothing is clipped.
func TestSheetsAreCenteredDialogsOnDesktop(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		`dialog.sheet { max-height: calc(100dvh - 1rem - env(safe-area-inset-top, 0px)); overflow-y: auto; }`,
		`  dialog.sheet:not(.side) { margin: auto; border-radius: .875rem; width: min(28rem, calc(100vw - 2rem)); max-height: calc(100dvh - 2rem);`,
		`  .sheet-stack.sheet-compact { flex-direction: row; justify-content: flex-end; margin: 1rem 0 0; }`,
		`  .sheet-stack.sheet-compact .sheet-cancel { order: -1;`,
		`dialog.sheet :focus-visible { outline: none;`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
}

func TestMoreButtonsAreSmallCircles(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		`:root button:is(.row-more, .side-more, .menu-btn) { flex: none; width: 1.5rem; height: 1.5rem; min-width: 0; min-height: 0; padding: 0; border-radius: 50%;`,
		`@media (pointer: coarse) { :root button:is(.row-more, .side-more, .menu-btn) { width: 2rem; height: 2rem; } }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
}

func TestChromeIsReadyForAnIOSHomeScreenApp(t *testing.T) {
	h := tokenHandler(t)
	page := do(h, req{method: "GET", path: "/"}).Body.String()
	for _, want := range []string{
		`<meta name="apple-mobile-web-app-capable" content="yes">`,
		`<meta name="apple-mobile-web-app-status-bar-style" content="black-translucent">`,
		`<a class="icon-btn" href="#/settings" aria-label="Settings" data-icon="gear"></a>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("index.html is missing %q", want)
		}
	}
	// iOS draws some of these as color emoji; chrome buttons use icons.js.
	for _, path := range []string{"/", "/static/more_menu.js", "/static/thread_view.js", "/static/inbox_view.js"} {
		body := do(h, req{method: "GET", path: path}).Body.String()
		for _, glyph := range []string{"&#9881;", "'⋮'", "'⋯'", "'👍'", "'×'", ">+</a>"} {
			if strings.Contains(body, glyph) {
				t.Errorf("%s still draws %s as text", path, glyph)
			}
		}
	}
}

// One line fills the 44px box with the text centered. The bar's corner
// follows the pane's; the box and Send & Archive are 22px capsules with true
// round ends, and the send button is a 32px circle. The send button has a 44px hit area, and the text keeps room on
// its right so no line runs under it.
func TestSendIconSitsInsideTheMessageBox(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		`.reply { --reply-r: 1.375rem; --send-inset: .375rem; --send-r: 1rem; }`,
		`[data-skin="air"] .reply { --bar-inset: .5rem; }`,
		`@supports (corner-shape: squircle) { :is(.topbar, .nav, .list, .detail, .reply) { corner-shape: squircle; } }`,
		`.reply-field { position: relative; }`,
		`.reply-field > .reply-text { display: block; min-height: 2.75rem; line-height: 1.5rem; padding: .5625rem 3rem .5625rem 1rem; border-radius: var(--reply-r); }`,
		`:root .reply .reply-field > button.send-btn { position: absolute; right: var(--send-inset); bottom: var(--send-inset); width: 2rem; height: 2rem; min-height: 0; padding: 0; border: 0; border-radius: var(--send-r);`,
		`.send-btn::after { content: ""; position: absolute; inset: -.375rem; }`,
		`.reply-row { display: flex; gap: .5rem; align-items: flex-end; }`,
		`:root .reply-row > button.reply-archive { flex: none; width: 2.75rem; height: 2.75rem; min-height: 0; padding: 0; display: grid; place-items: center; font-size: 1.1rem; color: var(--text); border: 1px solid var(--border); border-radius: var(--reply-r); background: var(--bg); box-shadow: none; }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
}

// Turning shortcut hints off in Settings hides every hint chip and the key
// on answer options; the shortcuts keep working.
func TestKeyHintsCanBeHidden(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	want := ":root[data-key-hints=\"off\"] .key-hint, :root[data-key-hints=\"off\"] button.option .key { display: none; }"
	if !strings.Contains(css, want) {
		t.Errorf("styles.css is missing %q", want)
	}
}

// The Air style is opt-in: it must be scoped to data-skin="air" and
// follow both the system dark mode and a forced theme.
func TestAirSkinIsScopedAndThemed(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		`:root[data-skin="air"] {`,
		`:root[data-skin="air"]:not([data-theme="light"]) {`,
		`:root[data-skin="air"][data-theme="dark"] {`,
		// The pane padding would sit under the sticky reply box and let
		// messages scroll through below it.
		`  [data-skin="air"] .detail:has(.reply) { padding-bottom: 0; }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
	if strings.Contains(css, `data-skin="glass"`) {
		t.Error(`styles.css still styles data-skin="glass"; the style is named air`)
	}
}

// Air keeps the layout and changes only how its parts look: floating panes,
// one-line borderless rows, pill actions and a dark pill primary button.
func TestAirSkinDesign(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		// Corners nest inside the window's: each radius is its parent's
		// minus the inset between them.
		`  --window-radius: 26px; --frame-inset: 10px;`,
		`  --pane-radius: calc(var(--window-radius) - var(--frame-inset));`,
		`  --card-radius: max(.5rem, calc(var(--pane-radius) - .5rem));`,
		`  [data-skin="air"] .app { gap: 1rem; padding: max(var(--frame-inset), env(safe-area-inset-top, 0px)) max(var(--frame-inset), env(safe-area-inset-right, 0px)) max(var(--frame-inset), env(safe-area-inset-bottom, 0px)) max(var(--frame-inset), env(safe-area-inset-left, 0px)); }`,
		`@media (display-mode: standalone) and (pointer: coarse) { :root[data-skin="air"] { --window-radius: 18px; } }`,
		`[data-skin="air"] .row-wrap { border-bottom: 0; }`,
		`[data-skin="air"] .row-wrap .row { flex-direction: row; align-items: center; }`,
		`[data-skin="air"] .row-top, [data-skin="air"] .row-bottom { display: contents; }`,
		`[data-skin="air"] .row[aria-current="true"], [data-skin="air"] .channel[aria-current="true"] { background: var(--current-tint); box-shadow: none; }`,
		`[data-skin="air"] .post[aria-current="true"] .post-bubble { outline: 0; background: color-mix(in srgb, var(--text) 8%, var(--surface)); }`,
		`[data-skin="air"] .side-section { margin-top: .5rem; padding: .3rem .3rem .35rem; border: 1px solid var(--glass-edge); border-radius: var(--card-radius); background: var(--glass); }`,
		`[data-skin="air"] .channel, [data-skin="air"] .section-toggle, [data-skin="air"] .side-more { -webkit-backdrop-filter: none; backdrop-filter: none; }`,
		`[data-skin="air"] .group-head .count::before, [data-skin="air"] .group-head .count::after { content: none; }`,
		`[data-skin="air"] .thread-head .cls-D, [data-skin="air"] .post-head .cls-D { display: none; }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
	// A current row is a tint, not a bar along its rounded edge.
	if strings.Contains(css, "inset 3px 0 0 var(--accent)") {
		t.Error("styles.css still draws the left accent bar on the current row")
	}
}

func TestAirPhoneTabBarAndRowsHaveNoBlocksOrGaps(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		`[data-skin="air"] .nav a[aria-current="page"] { color: var(--text); }`,
		"@media (min-width: 640px) {\n  [data-skin=\"air\"] .nav a[aria-current=\"page\"] { background: var(--surface);",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
}

// A menu inside the thread header draws flat items, not header pills.
func TestAirHeaderPillsSkipMenuItems(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	if !strings.Contains(css, `[data-skin="air"] .thread-head > .act, [data-skin="air"] .thread-head > .menu-btn {`) {
		t.Error("Air header pill rule must match only the header's own buttons")
	}
	// Each item blurring the page on its own drew a gray box per item.
	if !strings.Contains(css, `[data-skin="air"] .row-menu .act { border-color: transparent; background: transparent; box-shadow: none; -webkit-backdrop-filter: none; backdrop-filter: none; }`) {
		t.Error("Air menu items must not blur what is behind them")
	}
}

// My messages are flat tinted pills with the time outside, agent bubbles
// have no depth, and neither carries a shadow or gradient. Every bubble,
// feed posts too, takes one 22px radius token, with a quarter-size tail by
// the sender (top left for theirs, top right for mine) and a squircle where
// the browser has one.
func TestAirBubblesAreFlat(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		`border-radius: var(--bubble-tail) var(--bubble-r) var(--bubble-r) var(--bubble-r); background: var(--surface); box-shadow: none;`,
		`:root { --bubble-r: 1.375rem; --bubble-tail: calc(var(--bubble-r) / 4); }`,
		`border: 1px solid var(--border); border-radius: var(--bubble-tail) var(--bubble-r) var(--bubble-r) var(--bubble-r); padding: .6rem 2.75rem .6rem .8rem;`,
		`@supports (corner-shape: squircle) { [data-skin="air"] :is(.msg, .post-bubble) { corner-shape: squircle; } }`,
		`align-self: flex-end; max-width: 70%; border: 0; border-radius: var(--bubble-r) var(--bubble-tail) var(--bubble-r) var(--bubble-r); color: var(--text); background: var(--mine-tint); box-shadow: none;`,
		`[data-skin="air"] .msg.mine:not(.pending-answer) .msg-head { position: absolute; top: 100%; right: .25rem;`,
		`[data-skin="air"] .msg.mine:not(.pending-answer) .msg-head .who { display: none; }`,
		`:root[data-skin="air"] { --mine-tint: color-mix(in srgb, var(--text) 7%, transparent); --mine-solid: color-mix(in srgb, var(--text) 88%, var(--bg)); }`,
		`[data-skin="air"] .msg.mine:not(.pending-answer) { margin-bottom: 1rem; color: var(--bg); background: var(--mine-solid); }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
	if strings.Contains(css, "linear-gradient(160deg, var(--primary-top), var(--accent))") {
		t.Error("my bubble still has a gradient")
	}
}

// Subjects in Air's one-line rows start at the same x whether or not a row
// has a class badge or an unread dot.
func TestAirRowSubjectsLineUp(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		`[data-skin="air"] .row .cls-slot { flex: 0 0 4.75rem; }`,
		`[data-skin="air"] .row:not(.unread) .owner { margin-left: 1.1rem; }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
}

// On a hover device Air shows a row's ⋮ over the row's time: a bare circle,
// not a padded pill, and the time hides while the ⋮ shows.
func TestAirRowMoreIsABareCircleOverTheTime(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		`[data-skin="air"] .row-actions { position: absolute; right: .4rem; top: 50%; transform: translateY(-50%); padding: 0; border: 0; background: none; box-shadow: none; }`,
		`[data-skin="air"] .row-actions > .row-more { aspect-ratio: 1; border: 1px solid var(--glass-edge); background: var(--surface); box-shadow: var(--pane-shadow); }`,
		`[data-skin="air"] .row-wrap:is(:hover, :focus-within) .row .when { visibility: hidden; }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
	if strings.Contains(css, `[data-skin="air"] .row-actions .act { min-height: 26px;`) {
		t.Error("the Air row actions rule still stretches the ⋮ to 26px")
	}
}

func TestMenusAreGroupedScrollableAndQuietlyFocused(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		`.row-menu { position: fixed; inset: auto; margin: 0; padding: .3rem; min-width: 10rem; max-height: calc(100dvh - 1rem); overflow-y: auto;`,
		`.menu-sep { margin: .2rem .4rem; border: 0; border-top: 1px solid var(--border); }`,
		`.row-menu .act:focus-visible { outline: none; box-shadow: inset 0 0 0 2px color-mix(in srgb, var(--accent) 30%, transparent); }`,
		`.thread-menu { margin-left: auto; }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
}

func TestToastSitsBottomLeftWithATimeBar(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		`.toast { position: fixed; left: calc(1rem + env(safe-area-inset-left, 0px)); right: auto;`,
		`width: max-content; max-width: min(24rem, calc(100vw - 2rem));`,
		`.toast-bar { position: absolute; left: 0; right: 0; bottom: 0; height: 2px;`,
		`.toast.paused .toast-bar { animation-play-state: paused; }`,
		`@media (prefers-reduced-motion: reduce) { .toast-bar { display: none; } }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
	if strings.Contains(css, "margin: 0 auto; max-width: 28rem") {
		t.Error("the toast is still a centered bar")
	}
}

func TestSidebarDragMarksDoNotMoveTheLayout(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		`.side-section { position: relative; margin-top: .5rem;`,
		`.side-section.dragging, .channel-row.dragging { opacity: .4; }`,
		`.drop-before::before, .drop-after::before { content: ""; position: absolute;`,
		`.channels .side-section.drop-into { background: color-mix(in srgb, var(--accent) 12%, transparent);`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
}

// The stylesheet's width breakpoints are the tiers layout_model.js hands to
// the JS, so a breakpoint added on one side alone fails here.
func TestMediaQueriesUseTheLayoutTiers(t *testing.T) {
	model := do(tokenHandler(t), req{method: "GET", path: "/static/layout_model.js"}).Body.String()
	m := regexp.MustCompile(`TIERS = \[\[(\d+), 'single'\], \[(\d+), 'split'\], \[(\d+), 'full'\]\]`).FindStringSubmatch(model)
	if m == nil {
		t.Fatal("layout_model.js has no TIERS = [[n, 'single'], [n, 'split'], [n, 'full']]")
	}
	tiers := map[int]bool{}
	for _, v := range m[1:] {
		n, _ := strconv.Atoi(v)
		tiers[n] = true
	}
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, q := range regexp.MustCompile(`\((min|max)-width: (\d+)px\)`).FindAllStringSubmatch(css, -1) {
		n, _ := strconv.Atoi(q[2])
		if q[1] == "max" {
			n++
		}
		if !tiers[n] {
			t.Errorf("styles.css uses %s, which is not a layout tier %v", q[0], m[1:])
		}
	}
	for _, want := range []string{
		`@media (min-width: 640px) and (max-width: 899px) {`,
		`.app[data-rail]:not([data-rail-open]) .nav .nav-label`,
		`@media (min-width: 1100px) {`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
}

// The phone tier: a channel drawer behind the sidebar toggle, inputs that
// do not zoom iOS, ⋮ targets of 44px on touch, and the reply box seated on
// the keyboard.
func TestPhoneTierDrawerInputsTargetsAndKeyboard(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		"@media (max-width: 639px) {\n  .pane-toggle[data-pane=\"nav\"] { display: grid;",
		`.app[data-rail-open] .nav { top: 0; right: auto; width: min(85vw, 20rem);`,
		`.app[data-rail-open] .channels { display: block;`,
		`@media (pointer: coarse) { :root :is(input, textarea, select) { font-size: max(16px, 1em); } }`,
		`:root button:is(.row-more, .side-more, .menu-btn)::after { content: ""; position: absolute; inset: -.375rem; }`,
		`.app[data-kb]:not([data-rail-open]) .nav { display: none; }`,
		`.app[data-kb] .reply { bottom: 0; }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
}

// From the middle tiers up the page keeps out of every safe area (status
// bar, notch, home indicator) instead of padding only the top bar.
func TestWideLayoutsKeepOutOfSafeAreas(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		`  .app { padding: env(safe-area-inset-top, 0px) env(safe-area-inset-right, 0px) env(safe-area-inset-bottom, 0px) env(safe-area-inset-left, 0px); }`,
		`  .topbar { padding-top: .5rem; }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
}

// The 900-1099 tier resizes the list against the thread too, from its own
// saved width, clamped so the list keeps 16rem and the thread keeps 20rem
// (plus Air's gaps) whatever the window width; the rail stays fixed.
// Hiding the sidebar on a wide screen leaves the slim rail, the same rules
// the middle tiers use, instead of removing the pane; the list still hides
// outright.
func TestHiddenSidebarOnAWideScreenIsTheRail(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	js := do(tokenHandler(t), req{method: "GET", path: "/static/layout_view.js"}).Body.String()
	if strings.Contains(css, `.app[data-hide-nav] .nav {`) || strings.Contains(css, `.app[data-hide-nav] .nav,`) {
		t.Error("styles.css still removes the hidden sidebar instead of showing the rail")
	}
	for _, want := range []string{
		`  .app[data-hide-list] .list { display: none; }`,
		`  .app[data-rail]:not([data-rail-open]) .nav .nav-label`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
	for _, want := range []string{
		`app.toggleAttribute('data-rail', railed(mode, layout.hideNav));`,
		`const v = hidden ? (name === 'nav' ? RAIL_W : '0px') : w ? w + 'px' : '';`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("layout_view.js is missing %q", want)
		}
	}
}

func TestSplitTierListResizes(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		`  .app { grid-template-columns: 4rem clamp(16rem, var(--split-list-w, 22rem), calc(100% - 4rem - 22rem)) minmax(0, 1fr); }`,
		`  .pane-handle[data-pane="list"] { display: block; grid-area: list; }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
}

// On the rail a channel with only quiet threads (read notes, FYI) shows its
// count as a gray number in the badge's spot, and only when it has no badge.
func TestRailShowsTheQuietCountWhenThereIsNoBadge(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		`  .app[data-rail]:not([data-rail-open]) .nav :is(.badge-count, .channel-count, .channel-fyi) { position: absolute; top: 1px; right: 0; margin: 0; padding: 0 .3rem; font-size: .62rem; line-height: 1.4; }`,
		`  .app[data-rail]:not([data-rail-open]) .channel-count ~ .channel-fyi { display: none; }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
}

// A channel row's ⋮ sits over the right end of the row, where its counts
// are. Where the ⋮ is always shown (touch) the row keeps room for it, so
// the counts sit before it; where it appears on hover or focus, the counts
// hide while it shows. On the rail the gray count matches the badge's box
// exactly: an inset ring and the same weight, so only the fill differs.
func TestChannelCountsNeverSitUnderTheMoreButton(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		`@media (hover: none) { .channel-row .channel { padding-right: 2.5rem; } }`,
		`@media (hover: hover) { .channel-row:is(:hover, :has(:focus-visible, :popover-open)) .channel :is(.channel-count, .channel-fyi) { visibility: hidden; } }`,
		`  .app[data-rail]:not([data-rail-open]) .channel-fyi { border-radius: 999px; font-weight: 700; background: var(--surface); box-shadow: inset 0 0 0 1px var(--border); }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
}

// A narrow list pane stacks each Air row: line one carries the badge, dot,
// owner and time, line two the subject, so the subject keeps its width.
func TestAirRowsStackInANarrowList(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		`.list { container: list / inline-size; }`,
		"@container list (max-width: 30rem) {\n  [data-skin=\"air\"] .row-wrap .row { flex-direction: column; align-items: stretch; gap: .15rem; }",
		`  [data-skin="air"] .row-top, [data-skin="air"] .row-bottom { display: flex; }`,
		`  [data-skin="air"] .row .q { white-space: normal; display: -webkit-box; -webkit-box-orient: vertical; -webkit-line-clamp: 2; line-clamp: 2; }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
}

// Every row shows its class badge, Decision included, so no row starts with
// an empty slot.
func TestAirRowsShowTheDecisionBadge(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, gone := range []string{
		`[data-skin="air"] .row .cls-D { visibility: hidden; }`,
		`[data-skin="air"] .row .cls-slot:has(.cls-D) { display: none; }`,
	} {
		if strings.Contains(css, gone) {
			t.Errorf("styles.css still hides the Decision badge: %q", gone)
		}
	}
}

// The class chips and the folder tabs stay on one row that scrolls
// sideways, with a fade on the edge that has more: a bare sideways scroll
// had no affordance, so the last chips or tabs looked missing.
func TestClassChipsFadeWhereMoreScroll(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		`.chips { display: flex; gap: .5rem; overflow-x: auto;`,
		`@keyframes edge-fade { from { --fade-start: 0px; --fade-end: 2rem; }`,
		`.folders { display: flex; gap: .25rem; overflow-x: auto; padding: .25rem 0; scrollbar-width: none; }`,
		`  .chips, .folders { mask-image: linear-gradient(to right, transparent, #000 var(--fade-start), #000 calc(100% - var(--fade-end)), transparent); animation: edge-fade linear both; animation-timeline: scroll(self inline); }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
}

// On a phone each Settings choice row stays one row that scrolls sideways
// with the chip fade, and a touch-only device drops the shortcut hints
// switch, since it has no keyboard to show hints for.
func TestPhoneSettingsRowsScrollAndTouchDropsHints(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		"@media (max-width: 639px) {\n  .seg { flex-wrap: nowrap; overflow-x: auto; scrollbar-width: none; }\n  .seg > button { flex: none; padding-inline: .6rem; }\n}",
		"  @media (max-width: 639px) { .seg { mask-image: linear-gradient(to right, transparent, #000 var(--fade-start), #000 calc(100% - var(--fade-end)), transparent); animation: edge-fade linear both; animation-timeline: scroll(self inline); } }",
		`@media (hover: none) and (pointer: coarse) { .check-row:has(#key-hints) { display: none; } }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
}

// The connection state shows as a colored dot beside its word: gray while
// the page makes its first connection, green when connected, orange while
// reconnecting, red when offline. A phone's top bar
// has no room for the word "connected" next to the thread title, so there
// the dot stands alone; the word stays for screen readers and on hover, and
// any other state keeps its words on every screen.
func TestConnectionStateShowsAsADot(t *testing.T) {
	h := tokenHandler(t)
	for path, wants := range map[string][]string{
		"/static/app.js": {
			"fresh.dataset.conn = conn;",
			"fresh.title = fresh.textContent;",
			"let connState = 'connecting';",
		},
		"/static/styles.css": {
			`.fresh::before { content: ""; display: inline-block; width: .5rem; height: .5rem; margin-right: .375rem; border-radius: 50%; vertical-align: middle; background: var(--danger); }`,
			`.fresh[data-conn="connected"]::before { background: var(--c-T); }`,
			`.fresh[data-conn="reconnecting"]::before { background: var(--c-R); }`,
			`.fresh[data-conn="connecting"]::before { background: var(--muted); }`,
			`  .fresh[data-conn="connected"] { font-size: 0; }`,
			`  .fresh[data-conn="connected"]::before { margin-right: 0; }`,
		},
	} {
		body := do(h, req{method: "GET", path: path}).Body.String()
		for _, want := range wants {
			if !strings.Contains(body, want) {
				t.Errorf("%s is missing %q", path, want)
			}
		}
	}
}

// My messages are flat tinted pills with the time outside, agent bubbles
// have no depth, and neither carries a shadow or gradient.
// On touch a message's ⋮ is a bare icon, with no circle drawn on every bubble.
func TestTouchMessageMenuIsABareIcon(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	want := `@media (hover: none) { :root .msg-actions > button.row-more { border-color: transparent; background: transparent; box-shadow: none; -webkit-backdrop-filter: none; backdrop-filter: none; } }`
	if !strings.Contains(css, want) {
		t.Errorf("styles.css is missing %q", want)
	}
}

// A feed post's ⋮ sits in the bubble's top-right corner, and the bubble
// keeps room on its right so its first line never runs under the button. On
// touch the ⋮ is a bare icon, with no circle.
func TestFeedPostMenuSitsInTheBubbleCorner(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		`.post-bubble { position: relative; border: 1px solid var(--border);`,
		`.post-bubble > .post-menu { position: absolute; top: .35rem; right: .35rem; }`,
		`@media (hover: none) { :root .post-menu > button.row-more { border-color: transparent; background: transparent; box-shadow: none; -webkit-backdrop-filter: none; backdrop-filter: none; } }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
}

func TestTabsAreASegmentedControl(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		`.ui-tablist { display: inline-flex; gap: 2px; max-width: 100%; overflow-x: auto; padding: 2px; border-radius: .5625rem; background: var(--seg-track); }`,
		`.ui-tablist .ui-tab { min-height: 28px; padding: 0 .75rem; border: 0; border-radius: .4375rem; background: transparent; box-shadow: none;`,
		`.ui-tablist .ui-tab[aria-selected="true"] { background: var(--seg-on); color: var(--text); font-weight: 600;`,
		`.ui-check input, .ui-option input { width: 1em; height: 1em; min-height: 0; margin: 0; accent-color: var(--accent); }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
	if strings.Contains(css, "border-bottom-color: var(--accent)") {
		t.Error("tabs still draw an underline")
	}
}

func TestBarChartRowsShareColumnsAndStayGray(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		`.ui-bar-chart { display: grid; grid-template-columns: fit-content(40%) minmax(4rem, 1fr) auto;`,
		`.bar-row { display: grid; grid-column: 1 / -1; grid-template-columns: subgrid;`,
		`.bar-track { fill: var(--border); }`,
		`.bar-fill { fill: var(--accent); }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
}

func TestBadgesUseTheStateColors(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		`.state-info { color: var(--muted); }`,
		`.ui-badge { display: inline-block;`,
		`border: 1px solid currentColor; border-radius: 999px;`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
}

// Sizes are in rem so the Size setting (the root font size) scales the whole
// page. Only these stay in px: media queries (rem there ignores the root),
// hairlines of 2px or less, zero, the 999px pill radius, the 16px floor that
// stops iOS zooming into a field, the window corner and frame inset that
// match the OS window, and minimum touch target sizes.
func TestStylesUseRemOutsideTheExemptPx(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	exempt := []*regexp.Regexp{
		regexp.MustCompile(`@media[^{]*`),
		regexp.MustCompile(`(^|[^0-9.])(\.5|[0-2])px`),
		regexp.MustCompile(`999px`),
		regexp.MustCompile(`max\(16px, 1em\)`),
		regexp.MustCompile(`--window-radius: \d+px|--frame-inset: \d+px`),
		regexp.MustCompile(`min-(width|height): \d+px`),
	}
	for i, line := range strings.Split(css, "\n") {
		rest := line
		for _, re := range exempt {
			rest = re.ReplaceAllString(rest, "")
		}
		if m := regexp.MustCompile(`[0-9.]+px`).FindString(rest); m != "" {
			t.Errorf("styles.css:%d uses %s; use rem (or add a reasoned exemption): %s", i+1, m, strings.TrimSpace(line))
		}
	}
}

// Size sets the root font size per browser, and Settings offers it beside
// Theme.
func TestSizeSettingScalesTheRoot(t *testing.T) {
	h := tokenHandler(t)
	for path, want := range map[string]string{
		"/static/app.js":           "const applySize = (v) => { document.documentElement.style.fontSize = v === '100%' ? '' : v; };",
		"/static/settings_view.js": "const size = sizes.length ? segment('Size', sizes, getSize, setSize) : [];",
	} {
		if body := do(h, req{method: "GET", path: path}).Body.String(); !strings.Contains(body, want) {
			t.Errorf("%s is missing %q", path, want)
		}
	}
}

// Inside a thread the top bar names the thread, and below 900px it carries
// the back arrow, so going back never needs a scroll to the thread head. On
// a phone the tab bar steps aside while a thread is open and the reply box
// sits at the bottom, clear of the home indicator unless the keyboard is up.
func TestThreadTopBarNamesTheThreadAndKeepsBackInReach(t *testing.T) {
	h := tokenHandler(t)
	page := do(h, req{method: "GET", path: "/"}).Body.String()
	if !strings.Contains(page, `<a id="back" class="icon-btn topbar-back" href="#/inbox" aria-label="Back">←</a>`) {
		t.Error("index.html has no back arrow in the top bar")
	}
	app := do(h, req{method: "GET", path: "/static/app.js"}).Body.String()
	for _, want := range []string{"subjectOf(", "app.toggleAttribute('data-thread', route.name === 'item')", "$('back').href = lastFolderHash"} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js is missing %q", want)
		}
	}
	css := do(h, req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		`.topbar h1 { font-size: 1.1rem; margin: 0; flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }`,
		`.topbar-back, .thread-head .back { display: none; }`,
		`.topbar { display: flex; align-items: center; gap: .75rem; min-width: 0;`,
		`@media (max-width: 899px) { .app[data-thread] .topbar-back { display: grid; } }`,
		`  .app[data-thread] .pane-toggle[data-pane="nav"] { display: none; }`,
		`  .app[data-thread]:not([data-rail-open]) .nav { display: none; }`,
		`  .app[data-thread] .reply { bottom: 0; }`,
		`  .app[data-thread]:not([data-kb]) .reply { padding-bottom: calc(var(--bar-inset, .5rem) + env(safe-area-inset-bottom, 0px)); }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
}

// A phone is too narrow for a few nowrap columns, and a hidden scrollbar
// leaves the last one looking cut off, so A2UI table cells wrap there.
func TestPhoneA2UITableCellsWrap(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	want := `@media (max-width: 639px) { .ui-table .board :is(th, td) { padding-inline: .35rem; white-space: normal; overflow-wrap: normal; } }`
	if !strings.Contains(css, want) {
		t.Errorf("styles.css is missing %q", want)
	}
}

func TestChannelMessageBoxIsWired(t *testing.T) {
	h := tokenHandler(t)
	for path, wants := range map[string][]string{
		"/static/app.js": {
			"else if (inboxView.isComposerTarget(target)) inboxView.sendComposer();",
			"onMessage: (name) => { inboxView.setAgent(name); inboxView.focusComposer(); location.hash = '#/inbox'; render(); },",
		},
		"/static/sections_view.js": {"{ label: 'Message…', run: () => onMessage?.(c.name) }"},
		"/static/styles.css":       {".feed-compose { position: sticky; bottom: 0;"},
	} {
		body := do(h, req{method: "GET", path: path}).Body.String()
		for _, want := range wants {
			if !strings.Contains(body, want) {
				t.Errorf("%s is missing %q", path, want)
			}
		}
	}
}

// A channel feed lays the list out as a column so the message box sits at
// the bottom. The folder tabs and class chips scroll sideways, so as flex
// items they could shrink to nothing under a long feed; nothing in the
// column may shrink, the list scrolls instead.
func TestLongFeedKeepsFolderAndChipRows(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	for _, want := range []string{
		`.app[data-mode="feed"] .list > * { flex-shrink: 0; }`,
		// The box sits on the pane's bottom edge, as the thread's reply box
		// does, so no strip of the feed shows below it.
		`.list:has(> .feed-compose:not([hidden])) { padding-bottom: 0; }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css is missing %q", want)
		}
	}
}

// An inline-block line keeps its trailing newline inside the box, so the next
// line would continue on the same row; each diff line must be a block.
func TestDiffLinesStack(t *testing.T) {
	css := do(tokenHandler(t), req{method: "GET", path: "/static/styles.css"}).Body.String()
	if want := `.ui-code[data-variant="diff"] code > span { display: block;`; !strings.Contains(css, want) {
		t.Errorf("styles.css is missing %q", want)
	}
}
