package session

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A session started from a prompt gets its branch name and first title from
// the prompt's own words, so it can appear at once. A model-written title may
// replace the title later; the branch name never changes.

const (
	promptNameWords   = 5
	promptNameMaxLen  = 40
	promptTitleMaxLen = 60
	modelTitleMaxLen  = 80
)

// promptFillerWords carry no meaning in a branch name.
var promptFillerWords = map[string]bool{
	"a": true, "an": true, "the": true, "to": true, "of": true, "in": true, "on": true,
	"for": true, "and": true, "or": true, "is": true, "it": true, "that": true, "this": true,
	"with": true, "please": true, "can": true, "could": true, "you": true, "i": true, "we": true,
	"my": true, "me": true, "our": true, "lets": true, "let": true, "s": true, "be": true, "at": true,
}

// NameFromPrompt builds a session name (also the branch and worktree name)
// from the first meaningful words of prompt, with an optional prefix such as
// "jf-". It always returns a valid session name.
func NameFromPrompt(prompt, prefix string) string {
	var words, all []string
	var word strings.Builder
	flush := func() {
		if word.Len() == 0 {
			return
		}
		w := word.String()
		word.Reset()
		all = append(all, w)
		if !promptFillerWords[w] {
			words = append(words, w)
		}
	}
	for _, r := range strings.ToLower(prompt) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			word.WriteRune(r)
			continue
		}
		flush()
		if len(words) >= promptNameWords {
			break
		}
	}
	flush()
	if len(words) == 0 {
		words = all
	}
	slug := ""
	for i, w := range words {
		if i >= promptNameWords {
			break
		}
		next := w
		if slug != "" {
			next = slug + "-" + w
		}
		if len(next) > promptNameMaxLen {
			if slug == "" {
				slug = w[:promptNameMaxLen]
			}
			break
		}
		slug = next
	}
	if slug == "" {
		slug = "session"
	}
	if name := prefix + slug; prefix != "" && IsValidSessionName(name) {
		return name
	}
	return slug
}

// UniqueName returns base, or base with the lowest free numeric suffix, for
// which taken reports false.
func UniqueName(base string, taken func(string) bool) string {
	if !taken(base) {
		return base
	}
	for n := 2; n < 1000; n++ {
		if name := base + "-" + strconv.Itoa(n); !taken(name) {
			return name
		}
	}
	return base + "-" + NewInstanceID()[3:11]
}

// TitleFromPrompt returns the start of the prompt's first line as a display
// name, cut at a word boundary.
func TitleFromPrompt(prompt string) string {
	line := ""
	for _, candidate := range strings.Split(prompt, "\n") {
		if line = cleanTitleText(candidate); line != "" {
			break
		}
	}
	if utf8.RuneCountInString(line) <= promptTitleMaxLen {
		return line
	}
	runes := []rune(line)[:promptTitleMaxLen]
	cut := string(runes)
	if i := strings.LastIndex(cut, " "); i > promptTitleMaxLen/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,;:.-") + "…"
}

// CleanModelTitle tidies a title written by a model and reports whether it is
// usable as a display name.
func CleanModelTitle(raw string) (string, bool) {
	title := ""
	for _, candidate := range strings.Split(raw, "\n") {
		if title = cleanTitleText(candidate); title != "" {
			break
		}
	}
	// Compare the prefix in place: lowercasing the whole title can change its
	// byte length, which would put the cut in the wrong spot.
	if len(title) >= 6 && strings.EqualFold(title[:6], "title:") {
		title = strings.TrimSpace(title[6:])
	}
	title = strings.Trim(title, "\"'`*# ")
	title = strings.TrimRight(title, ".")
	if title == "" || !utf8.ValidString(title) || utf8.RuneCountInString(title) > modelTitleMaxLen || !IsValidDisplayName(title) {
		return "", false
	}
	return title, true
}

// cleanTitleText drops control characters and collapses runs of whitespace.
// It also drops invisible format characters (direction overrides, zero-width
// marks), which could make a generated title read as something it is not.
func cleanTitleText(text string) string {
	clean := strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r):
			return ' '
		case unicode.Is(unicode.Cf, r) || r == utf8.RuneError:
			return -1
		}
		return r
	}, text)
	return strings.Join(strings.Fields(clean), " ")
}

// ReplaceDisplayName sets the display name to next only while it still equals
// current, so a generated title never overwrites a name the owner typed. It
// reports whether the name changed.
func ReplaceDisplayName(sessionName, current, next string) (bool, error) {
	if !IsValidDisplayName(next) {
		return false, nil
	}
	changed := false
	err := updateSessionQuietly(sessionName, func(s *Session) {
		if s.DisplayName == current && next != current {
			s.DisplayName = next
			changed = true
		}
	})
	return changed, err
}
