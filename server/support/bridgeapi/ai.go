package bridgeapi

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const AI = "telegram_ai_v1"
const AIHeader = "X-ZTAPI-AI"
const MaxAIMediaActionBody = 7 << 20
const MaxAIReply = 24 << 20

func AIEnabled() bool {
	if os.Getenv("TELEGRAM_AI_ENABLED") != "true" {
		return false
	}
	pause := strings.TrimSpace(os.Getenv("TELEGRAM_AI_PAUSE_FILE"))
	if pause == "" {
		return true // Legacy installations without the runtime switch.
	}
	if !filepath.IsAbs(pause) || filepath.Clean(pause) != pause {
		return false
	}
	dir := filepath.Dir(pause)
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		return false
	}
	// A leftover mount point alone is not a control directory.
	if dir == "/run/ztapi-s90" {
		info, err := os.ReadFile("/proc/self/mountinfo")
		if err != nil || pause != "/run/ztapi-s90/pause" || !controlMounted(info, dir) {
			return false
		}
	}
	_, err := os.Lstat(pause)
	return errors.Is(err, os.ErrNotExist)
}

func controlMounted(info []byte, dir string) bool {
	found := false
	for _, line := range strings.Split(string(info), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 5 && fields[4] == dir {
			if found || strings.SplitN(fields[5], ",", 2)[0] != "ro" {
				return false
			}
			found = true
		}
	}
	return found
}

func AIAllowed(uid int) bool {
	if uid <= 0 || !AIEnabled() {
		return false
	}
	raw := strings.TrimSpace(os.Getenv("TELEGRAM_AI_ALLOW_UIDS"))
	if raw == "*" {
		return true
	}
	allowed := false
	for _, part := range strings.Split(raw, ",") {
		s := strings.TrimSpace(part)
		n, err := strconv.Atoi(s)
		if err != nil || n <= 0 || strconv.Itoa(n) != s {
			return false
		}
		allowed = allowed || n == uid
	}
	return allowed
}
func BodyLimit(header string) int64 {
	if header == AI && AIEnabled() {
		return MaxAIMediaActionBody
	}
	return MaxActionBody
}
func AITimeout() time.Duration { return 190 * time.Second }

type AIKey struct {
	ID           int
	Name, Prefix string
	Quota        int64
	Unlimited    bool
	Expires      int64
	Limits       string
	Copyable     bool
	Disabled     string
}
type AIOption struct {
	Ratio, Size, Quality, Price, EditPrice string
	Metered                                bool
}
type AIModel struct {
	ID, Family, Version, Price string
	Vision                     bool
	Options                    []AIOption
}
type Turn struct{ Question, Answer string }
type AIInput struct {
	Op, Generation, Task, Model, Version, Text, Size, Quality string
	Media                                                     []byte
	History                                                   []Turn
}
type AIMain struct {
	UserID, TokenID int
	Hash            string
	Input           AIInput
}
type AIResult struct {
	Consent               string `json:",omitempty"`
	Keys                  []AIKey
	Key                   *AIKey
	Hash                  string `json:",omitempty"`
	Balance               int64
	Models                []AIModel
	Text, RequestID, Mime string
	Image                 []byte
	Charged               int64
}

var aiID = regexp.MustCompile("^[0-9a-f]{64}$")

// Only these two private operations survive an inference shutdown.
func (a *AIInput) AllowedOnBridge() bool {
	return a != nil && a.Valid() && (AIEnabled() || a.Op == "status" || a.Op == "revoke")
}

func (a AIInput) Valid() bool {
	switch a.Op {
	case "offer", "accept", "decline":
		if a.Op == "offer" && a.Task != "" || a.Op != "offer" && !aiID.MatchString(a.Task) {
			return false
		}
		return a.Generation == "" && a.Model == "" && a.Text == "" && a.Version == "" && a.Quality == "" && a.Size == "" && len(a.Media) == 0 && len(a.History) == 0
	case "status", "revoke":
		return (aiID.MatchString(a.Generation) || a.Op == "status" && a.Generation == "") && a.Task == "" && a.Model == "" && a.Version == "" && a.Text == "" && a.Size == "" && a.Quality == "" && len(a.Media) == 0 && len(a.History) == 0
	case "catalog":
		return true
	case "ack":
		return aiID.MatchString(a.Task) && aiID.MatchString(a.Generation) && a.Model == "" && a.Text == "" && a.Version == "" && a.Quality == "" && a.Size == "" && len(a.Media) == 0 && len(a.History) == 0
	case "invoke", "lookup":
		if !aiID.MatchString(a.Task) || !aiID.MatchString(a.Generation) || len(a.Text) > 520<<10 || len(a.Media) > 3<<20 || len(a.History) > 8 {
			return false
		}
		n := 0
		for _, t := range a.History {
			n += len(t.Question) + len(t.Answer)
		}
		return n <= 24<<10
	}
	return false
}
