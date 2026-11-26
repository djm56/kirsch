package app

import (
	"fmt"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/model"
)

// outputReserve is the headroom reserved for the model's response.
// plan §6.3.
const outputReserve = 4096

// estimateTokens approximates the token count of the request that will be built
// from the system prompt, the user's text, the current conversation, and the
// tool definitions. It uses the plan's chars/4 rule with no tokenizer.
func estimateTokens(system, userText string, conv *agent.Conversation, tools agent.Tools) int {
	if tools == nil {
		return 0
	}
	total := len(system) + len(userText)
	for _, msg := range conv.Messages {
		total += messageChars(msg)
	}
	for _, spec := range tools.Describe() {
		total += len(spec.Name) + len(spec.Description) + len(spec.InputSchema)
	}
	return total / 4
}

// messageChars returns the raw character count of every textual field in a
// message. It deliberately does not recurse deeply into JSON; the estimate is
// intentionally rough.
func messageChars(msg agent.Message) int {
	n := 0
	for _, b := range msg.Content {
		switch b.Kind {
		case agent.BlockText:
			n += len(b.Text)
		case agent.BlockThinking:
			if b.Thinking != nil {
				n += len(b.Thinking.Text) + len(b.Thinking.Signature) + len(b.Thinking.Data)
			}
		case agent.BlockToolCall:
			if b.ToolCall != nil {
				n += len(b.ToolCall.ID) + len(b.ToolCall.Name) + len(b.ToolCall.Input)
			}
		case agent.BlockToolResult:
			if b.Result != nil {
				n += len(b.Result.CallID) + len(b.Result.Content) + len(b.Result.ErrorKind)
			}
		}
	}
	return n
}

// compactPercent returns the estimated budget consumption as a percentage of
// (contextWindow - outputReserve). Values above 100 mean the request exceeds
// the budget; the caller surfaces context_overflow instead of sending.
func compactPercent(estimated, contextWindow int) int {
	budget := contextWindow - outputReserve
	if budget <= 0 || estimated < 0 {
		return 0
	}
	return estimated * 100 / budget
}

// costCapEstimate returns the most one turn's first request can cost in US
// dollars: inputTokens at the model's input rate plus maxOutput tokens at its
// output rate. The second return is false when the model's pricing kind is not
// per_token, because a flat or unknown model has no rates to price with.
func costCapEstimate(info model.ModelInfo, inputTokens, maxOutput int) (float64, bool) {
	if info.Pricing != model.PricingPerToken {
		return 0, false
	}
	return float64(inputTokens)*info.InputPerMTok/1e6 + float64(maxOutput)*info.OutputPerMTok/1e6, true
}

// costCapCheck reports whether a turn is refused by the session cost cap, and
// the estimate it compared. The turn is refused when a cap is set (capUSD above
// zero), the model's pricing kind is per_token, and spent plus the estimate is
// greater than capUSD; a total equal to the cap passes. A flat or unknown model is
// never refused.
//
// Submit calls it once, before the turn starts. Rounds of a running turn after
// the first request are not checked, so a turn that started under the cap can
// finish above it.
func costCapCheck(capUSD, spent float64, info model.ModelInfo, inputTokens int) (refused bool, estimate float64) {
	if capUSD <= 0 {
		return false, 0
	}
	estimate, ok := costCapEstimate(info, inputTokens, info.MaxOutput)
	if !ok {
		return false, 0
	}
	return spent+estimate > capUSD, estimate
}

// costCapNotice is the text of the notice card for a refused turn. Each amount
// is shown to two decimals.
func costCapNotice(spent, capUSD, estimate float64) string {
	return fmt.Sprintf("budget cap reached — $%.2f spent of $%.2f; this turn could cost up to $%.2f",
		spent, capUSD, estimate)
}

// costCapStatusLine is the budget line /status shows. With no cap (capUSD not
// above zero) it is "none". With a cap it depends on the model's pricing kind:
// a per_token model shows spent against the cap, and a flat or unknown model
// says the cap is not applied and why.
func costCapStatusLine(capUSD, spent float64, pricing model.Pricing) string {
	if capUSD <= 0 {
		return "none"
	}
	switch pricing {
	case model.PricingPerToken:
		return fmt.Sprintf("$%.2f of $%.2f", spent, capUSD)
	case model.PricingFlat:
		return fmt.Sprintf("$%.2f cap not applied — flat-rate endpoint", capUSD)
	default:
		return fmt.Sprintf("$%.2f cap not applied — cost unknown", capUSD)
	}
}
