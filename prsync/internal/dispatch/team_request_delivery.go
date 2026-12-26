package dispatch

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/chorong-sh/chorong/prsync/internal/config"
	"github.com/chorong-sh/chorong/prsync/internal/herdr"
	"github.com/chorong-sh/chorong/prsync/internal/runlog"
)

const (
	// teamRequestStartTimeout matches herdr agent prompt --wait's 5s window
	// for observing working or blocked after submitting typed input.
	teamRequestStartTimeout = 5 * time.Second
	// teamRequestReadLines bounds the recent terminal snapshot read for
	// refusal and skill-start inspection.
	teamRequestReadLines = 80
	// maxRefusalDetailLen caps the output snippet stored in Item.Detail.
	maxRefusalDetailLen = 200
)

var typedOnlyRefusalPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)disable-model-invocation`),
	regexp.MustCompile(`(?i)model invocation (is )?disabled`),
	regexp.MustCompile(`(?i)\b(cannot|can't|can not|unable to|not able to|not allowed to|not permitted to)\b.{0,50}\b(invoke|run|execute|trigger|call)\b.{0,40}\b(user[- ]?(only|invoked)|slash command|skill)\b`),
	regexp.MustCompile(`(?i)\b(can only|must|needs? to|has to|have to|should only)\b.{0,30}\b(be )?(invoked|run|executed|triggered|typed|entered)\b.{0,35}\b(by (the |a )?(user|human)|manually|directly|as typed input|from (the |your )?(prompt|input|keyboard|terminal|cli))\b`),
	regexp.MustCompile(`(?i)\bonly (the |a )?(user|human) can (invoke|run|execute|trigger|type)\b`),
	regexp.MustCompile(`(?i)\b(user[- ]only|user[- ]invoked) (skill|slash command|command)\b`),
	regexp.MustCompile(`(?i)\b(must|needs? to|has to|have to) be typed\b`),
	regexp.MustCompile(`(?i)\bonly (works?|triggers?|runs?) when typed\b`),
	regexp.MustCompile(`(?i)\b(please|you(?:'ll| will| must| should)? (?:need to |have to )?)(type|enter)\b.{0,30}\b(the |this |that )?(slash )?command\b`),
	regexp.MustCompile(`(?i)\b(type|enter) (it|the command|this command|that command) (yourself|directly|manually)\b`),
	regexp.MustCompile(`(?i)\b(pasted text|paste).{0,40}\b(does not|doesn't|won't|cannot|can't)\b.{0,30}\b(trigger|invoke|run|count as typed)\b`),
}

// extractLeadingSlashCommand returns the leading slash command token (such as
// "/pre-review") if s begins with one, or "" otherwise.
func extractLeadingSlashCommand(s string) string {
	trimmed := strings.TrimSpace(s)
	if len(trimmed) < 2 || trimmed[0] != '/' {
		return ""
	}
	if trimmed[1] == '/' || unicode.IsSpace(rune(trimmed[1])) {
		return ""
	}
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

// flattenSingleLine collapses line breaks and surrounding whitespace into
// single spaces so a leading slash command and any trailing instructions stay
// on one line for typed-input or single-line prompt delivery.
func flattenSingleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func shouldFlattenTeamRequest(body string, cfg config.Config) bool {
	switch cfg.TeamRequestDelivery {
	case config.TeamRequestDeliveryPrompt:
		return false
	case config.TeamRequestDeliveryTyped, config.TeamRequestDeliverySingleLine:
		return true
	default:
		return extractLeadingSlashCommand(body) != ""
	}
}

func shouldUseTypedTeamRequest(rendered string, cfg config.Config) (want, required bool) {
	switch cfg.TeamRequestDelivery {
	case config.TeamRequestDeliveryTyped:
		return true, true
	case config.TeamRequestDeliverySingleLine, config.TeamRequestDeliveryPrompt:
		return false, false
	default:
		return extractLeadingSlashCommand(rendered) != "", false
	}
}

func sendTeamRequestPrompt(
	ctx context.Context,
	h Herdr,
	cfg config.Config,
	clock Clock,
	sleeper Sleeper,
	item Item,
	pane string,
	rendered string,
	deadline time.Time,
) Item {
	isSlash := extractLeadingSlashCommand(rendered) != ""
	var beforeOutput string
	haveBefore := false
	if isSlash {
		beforeOutput, haveBefore = readPaneOutput(ctx, h, pane)
	}

	wantTyped, requiredTyped := shouldUseTypedTeamRequest(rendered, cfg)
	if wantTyped {
		ti, ok := h.(TypedInput)
		if !ok {
			if requiredTyped {
				item.Action = ActionFailed
				item.PaneID = pane
				item.Detail = "typed input delivery not supported by herdr client"
				return item
			}
		} else {
			return sendTypedTeamRequest(ctx, h, ti, cfg, clock, sleeper, item, pane, rendered, isSlash, beforeOutput, haveBefore, deadline)
		}
	}

	out := h.Prompt(ctx, pane, rendered, cfg.WaitUntil, cfg.DispatchTimeout)
	if isSlash && out.Status == herdr.PromptStalled {
		return classifyNoStartOrRefusal(ctx, h, item, pane, rendered, beforeOutput, haveBefore, "herdr prompt stalled; skill did not start")
	}
	res := finishAgentOutcome(ctx, h, cfg, clock, sleeper, item, pane, rendered, out, deadline)
	if isSlash && res.Action == ActionDispatched {
		return verifySlashCommandOutcome(ctx, h, pane, rendered, beforeOutput, haveBefore, res)
	}
	return res
}

func sendTypedTeamRequest(
	ctx context.Context,
	h Herdr,
	ti TypedInput,
	cfg config.Config,
	clock Clock,
	sleeper Sleeper,
	item Item,
	pane string,
	rendered string,
	isSlash bool,
	beforeOutput string,
	haveBefore bool,
	deadline time.Time,
) Item {
	beforeAgent, err := snapshotPane(ctx, h, pane)
	if err != nil {
		item.Action = ActionFailed
		item.PaneID = pane
		item.Detail = err.Error()
		return item
	}
	if beforeAgent.AgentStatus == "blocked" {
		item.Action = ActionFailed
		item.PaneID = pane
		item.Detail = "herdr typed input: agent_blocked"
		return item
	}

	if err := ti.SendText(ctx, pane, rendered); err != nil {
		item.Action = ActionFailed
		item.PaneID = pane
		item.Detail = fmt.Sprintf("herdr pane send-text: %v", err)
		return item
	}
	if err := ti.SendKeys(ctx, pane, "enter"); err != nil {
		item.Action = ActionFailed
		item.PaneID = pane
		item.Detail = fmt.Sprintf("herdr pane send-keys: %v", err)
		return item
	}

	startTimeout := teamRequestStartTimeout
	if remaining := deadline.Sub(clock.Now()); remaining < startTimeout {
		if remaining > 0 {
			startTimeout = remaining
		} else {
			startTimeout = time.Millisecond
		}
	}

	startOut := h.Wait(ctx, pane, []string{"working", "blocked"}, startTimeout)
	switch startOut.Status {
	case herdr.PromptMatched:
		return finishTypedStarted(ctx, h, cfg, clock, sleeper, item, pane, rendered, isSlash, beforeOutput, haveBefore, startOut, deadline)
	case herdr.PromptTimeout:
		return handleTypedStartTimeout(ctx, h, cfg, clock, sleeper, item, pane, rendered, isSlash, beforeAgent, beforeOutput, haveBefore, deadline)
	case herdr.PromptStalled:
		return classifyNoStartOrRefusal(ctx, h, item, pane, rendered, beforeOutput, haveBefore, "typed slash command stalled; skill did not start")
	default:
		item.Action = ActionFailed
		item.PaneID = pane
		if startOut.Err != nil {
			item.Detail = startOut.Err.Error()
		} else {
			item.Detail = "herdr wait failed after typed input"
		}
		return item
	}
}

func finishTypedStarted(
	ctx context.Context,
	h Herdr,
	cfg config.Config,
	clock Clock,
	sleeper Sleeper,
	item Item,
	pane string,
	rendered string,
	isSlash bool,
	beforeOutput string,
	haveBefore bool,
	startOut herdr.PromptOutcome,
	deadline time.Time,
) Item {
	out := startOut
	if holdsTurn(startOut.Agent.AgentStatus) && !settleTerminal(startOut.Agent.AgentStatus, cfg.WaitUntil) {
		remaining := deadline.Sub(clock.Now())
		if remaining <= 0 {
			return timeoutItem(item, pane, rendered)
		}
		out = h.Wait(ctx, pane, cfg.WaitUntil, remaining)
	}
	res := finishAgentOutcome(ctx, h, cfg, clock, sleeper, item, pane, rendered, out, deadline)
	if isSlash && res.Action == ActionDispatched {
		return verifySlashCommandOutcome(ctx, h, pane, rendered, beforeOutput, haveBefore, res)
	}
	return res
}

func handleTypedStartTimeout(
	ctx context.Context,
	h Herdr,
	cfg config.Config,
	clock Clock,
	sleeper Sleeper,
	item Item,
	pane string,
	rendered string,
	isSlash bool,
	beforeAgent herdr.Agent,
	beforeOutput string,
	haveBefore bool,
	deadline time.Time,
) Item {
	if isSlash {
		if afterOutput, ok := readPaneOutput(ctx, h, pane); ok {
			delta := afterOutput
			if haveBefore {
				delta = newOutputDelta(beforeOutput, afterOutput)
			}
			if action, detail := classifySlashCommandOutput(delta, rendered); action != "" {
				return slashFailureItem(ctx, item, pane, rendered, action, detail)
			}
		}
	}
	snap, err := snapshotPane(ctx, h, pane)
	if err == nil && beforeAgent.StateChangeSeq > 0 && snap.StateChangeSeq > beforeAgent.StateChangeSeq {
		return finishTypedStarted(ctx, h, cfg, clock, sleeper, item, pane, rendered, isSlash, beforeOutput, haveBefore, herdr.PromptOutcome{
			Status: herdr.PromptMatched,
			Agent:  snap,
		}, deadline)
	}
	return slashFailureItem(ctx, item, pane, rendered, ActionNoSkillStart, "agent did not start after typed slash command")
}

func classifyNoStartOrRefusal(
	ctx context.Context,
	h Herdr,
	item Item,
	pane string,
	rendered string,
	beforeOutput string,
	haveBefore bool,
	defaultDetail string,
) Item {
	if afterOutput, ok := readPaneOutput(ctx, h, pane); ok {
		delta := afterOutput
		if haveBefore {
			delta = newOutputDelta(beforeOutput, afterOutput)
		}
		if action, detail := classifySlashCommandOutput(delta, rendered); action != "" {
			return slashFailureItem(ctx, item, pane, rendered, action, detail)
		}
	}
	return slashFailureItem(ctx, item, pane, rendered, ActionNoSkillStart, defaultDetail)
}

func verifySlashCommandOutcome(
	ctx context.Context,
	h Herdr,
	pane string,
	rendered string,
	beforeOutput string,
	haveBefore bool,
	item Item,
) Item {
	afterOutput, ok := readPaneOutput(ctx, h, pane)
	if !ok {
		return item
	}
	delta := afterOutput
	if haveBefore {
		delta = newOutputDelta(beforeOutput, afterOutput)
	}
	action, detail := classifySlashCommandOutput(delta, rendered)
	if action == "" {
		return item
	}
	return slashFailureItem(ctx, item, pane, rendered, action, detail)
}

func slashFailureItem(ctx context.Context, item Item, pane, rendered, action, detail string) Item {
	item.Action = action
	item.PaneID = pane
	item.RenderedPrompt = rendered
	item.Detail = detail
	runlog.FromContext(ctx).Info("team_request_slash_outcome",
		"pane_id", pane,
		"action", action,
		"detail", detail,
	)
	return item
}

func readPaneOutput(ctx context.Context, h Herdr, pane string) (string, bool) {
	reader, ok := h.(OutputReader)
	if !ok {
		return "", false
	}
	out, err := reader.ReadAgent(ctx, pane, teamRequestReadLines)
	if err != nil {
		runlog.FromContext(ctx).Warn("team_request_read_output_failed", "pane_id", pane, "error", err.Error())
		return "", false
	}
	return out, true
}

// newOutputDelta returns the portion of after that was not already present at
// the top of after relative to before. It handles both pure append and TUI
// screens where a prompt box is redrawn below the new reply.
func newOutputDelta(before, after string) string {
	if before == "" {
		return after
	}
	if after == "" || before == after {
		return ""
	}
	bLines := trimTrailingBlankLines(splitLines(before))
	aLines := trimTrailingBlankLines(splitLines(after))
	if slices.Equal(bLines, aLines) {
		return ""
	}
	if len(bLines) == 0 {
		return strings.Join(aLines, "\n")
	}

	bestLen := 0
	for start := 0; start < len(bLines); start++ {
		maxLen := min(len(bLines)-start, len(aLines))
		if maxLen <= bestLen {
			break
		}
		matched := 0
		hasNonBlank := false
		for matched < maxLen && bLines[start+matched] == aLines[matched] {
			if strings.TrimSpace(aLines[matched]) != "" {
				hasNonBlank = true
			}
			matched++
		}
		if hasNonBlank && matched > bestLen {
			bestLen = matched
		}
	}
	if bestLen == 0 {
		return strings.Join(aLines, "\n")
	}
	return strings.Join(aLines[bestLen:], "\n")
}

func splitLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.Split(s, "\n")
}

func trimTrailingBlankLines(lines []string) []string {
	end := len(lines)
	for end > 0 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	return lines[:end]
}

// classifySlashCommandOutput inspects new terminal output produced after
// sending a leading slash command and classifies typed-only refusals or
// explicit unknown-skill errors.
func classifySlashCommandOutput(delta, sentPrompt string) (action, detail string) {
	cmd := extractLeadingSlashCommand(sentPrompt)
	if cmd == "" || strings.TrimSpace(delta) == "" {
		return "", ""
	}
	filtered := stripEchoedPromptLines(delta, sentPrompt)
	normalized := strings.Join(strings.Fields(filtered), " ")
	if normalized == "" {
		return "", ""
	}

	for _, re := range typedOnlyRefusalPatterns {
		if loc := re.FindStringIndex(normalized); loc != nil {
			return ActionRefusedTypedOnly, snippetAround(normalized, loc[0], loc[1])
		}
	}

	cmdQuoted := regexp.QuoteMeta(cmd)
	cmdBoundary := `(?:$|[\s\x60'".,;:!?)])`
	cmdRefusalPatterns := []*regexp.Regexp{
		regexp.MustCompile(`(?i)\b(?:please|you(?:'ll| will| must| should)? (?:need to |have to )?)(?:type|enter|run|invoke)\b.{0,35}` + cmdQuoted + cmdBoundary),
		regexp.MustCompile(`(?i)\b(?:type|enter|run|invoke)\b.{0,25}` + cmdQuoted + cmdBoundary + `.{0,30}\b(?:yourself|directly|manually|in (?:the |your )?(?:terminal|prompt|input|chat|cli))\b`),
		regexp.MustCompile(`(?i)\b(?:cannot|can't|can not|unable to|not able to)\b.{0,35}\b(?:invoke|run|execute|trigger)\b.{0,25}` + cmdQuoted + cmdBoundary),
		regexp.MustCompile(`(?i)` + cmdQuoted + cmdBoundary + `.{0,40}\b(?:must be typed|needs? to be typed|has to be typed|can only be invoked|cannot be invoked|can't be invoked|user[- ]only|user[- ]invoked)\b`),
	}
	for _, re := range cmdRefusalPatterns {
		if loc := re.FindStringIndex(normalized); loc != nil {
			return ActionRefusedTypedOnly, snippetAround(normalized, loc[0], loc[1])
		}
	}

	skill := strings.TrimPrefix(cmd, "/")
	targetAlt := `(?:` + cmdQuoted + `|` + regexp.QuoteMeta(skill) + `)` + cmdBoundary
	noStartPatterns := []*regexp.Regexp{
		regexp.MustCompile(`(?i)\b(?:unknown|unrecognized|invalid) (?:slash )?(?:command|skill)\b.{0,20}` + targetAlt),
		regexp.MustCompile(`(?i)` + targetAlt + `.{0,25}\b(?:is not a recognized|not found|unknown (?:slash )?(?:command|skill))\b`),
	}
	for _, re := range noStartPatterns {
		if loc := re.FindStringIndex(normalized); loc != nil {
			return ActionNoSkillStart, snippetAround(normalized, loc[0], loc[1])
		}
	}

	return "", ""
}

func stripEchoedPromptLines(delta, sentPrompt string) string {
	sentFlat := flattenSingleLine(sentPrompt)
	if sentFlat == "" {
		return delta
	}
	lines := splitLines(delta)
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		trimmed = strings.TrimLeft(trimmed, "❯>$ ")
		trimmedFlat := flattenSingleLine(trimmed)
		if trimmedFlat != "" && (trimmedFlat == sentFlat || strings.HasPrefix(sentFlat, trimmedFlat) && len(trimmedFlat) >= 16) {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

func snippetAround(s string, start, end int) string {
	const pad = 40
	lo := max(0, start-pad)
	hi := min(len(s), end+pad)
	out := strings.TrimSpace(s[lo:hi])
	if len(out) > maxRefusalDetailLen {
		out = strings.TrimSpace(out[:maxRefusalDetailLen]) + "..."
	}
	return out
}
