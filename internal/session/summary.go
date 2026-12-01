package session

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// SummaryRunes is the most runes of an assistant text LastAssistantText returns.
const SummaryRunes = 300

// summaryLine is the part of a transcript line LastAssistantText reads.
type summaryLine struct {
	Type      string    `json:"type"`
	Timestamp time.Time `json:"timestamp"`
	Message   struct {
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// LastAssistantText is the text of the newest assistant message with a text block in the transcript at path,
// written at or after since (any time when since is zero): its last text block, as one line with the whitespace
// collapsed and the control sequences stripped, cut to SummaryRunes. Messages with tool calls only and synthetic
// ones are skipped. It is empty when the transcript is missing, unreadable or has no such message; a line of a
// shape it doesn't know is skipped, never an error. It reads the file as a stream: call it off the UI goroutine.
func LastAssistantText(path string, since time.Time) string {
	if path == "" {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	var last string
	r := bufio.NewReader(f)
	for {
		b, err := r.ReadBytes('\n')
		if len(b) > 0 {
			if s := assistantText(b, since); s != "" {
				last = s
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return ""
		}
	}
	return last
}

// assistantText is the cleaned last text block of the transcript line b, or "" when b is not an assistant message
// since then with a text in it.
func assistantText(b []byte, since time.Time) string {
	var l summaryLine
	if json.Unmarshal(b, &l) != nil || l.Type != "assistant" || l.Message.Model == "<synthetic>" || l.Timestamp.Before(since) {
		return ""
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(l.Message.Content, &blocks) != nil { // a string or another shape: nothing to show
		return ""
	}
	for i := len(blocks) - 1; i >= 0; i-- {
		if blocks[i].Type != "text" {
			continue
		}
		if s := oneLine(blocks[i].Text); s != "" {
			return s
		}
	}
	return ""
}

// oneLine strips the control sequences of s, collapses its whitespace to single spaces and cuts it to SummaryRunes.
func oneLine(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r):
			return -1
		}
		return r
	}, ansi.Strip(s))
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > SummaryRunes {
		s = strings.TrimSpace(string(r[:SummaryRunes]))
	}
	return s
}
