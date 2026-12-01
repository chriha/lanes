package session

import "time"

// SummaryRunes is the most runes of an assistant text LastAssistantText returns.
const SummaryRunes = 300

// LastAssistantText is the text of the newest assistant message with a text block in the transcript at path,
// written at or after since.
func LastAssistantText(path string, since time.Time) string { return "" }
