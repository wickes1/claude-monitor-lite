// costs.go - What a Claude account's usage would have cost at API prices.
//
// A plan's limits are percentages of an amount Claude does not state. Claude
// Code's own transcripts record the tokens of every response, so each limit
// can also say what the usage in its window would have cost through the API.
//
// It covers Claude Code on this computer: usage from claude.ai or another
// machine counts towards the percentage and leaves no transcript here.

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	sessionWindow = 5 * time.Hour
	weeklyWindow  = 7 * 24 * time.Hour
)

// modelPrice is a model's API list price in USD per million tokens. The other
// rates follow from the input price, the same way for every model.
type modelPrice struct {
	input, output, cacheRead float64
}

// modelPrices is https://platform.claude.com/docs/en/about-claude/pricing as
// of 2026-12-24. A model missing here is not guessed at: the amounts it is
// part of are marked as incomplete, and the log names it.
var modelPrices = map[string]modelPrice{
	"claude-fable-5-2":  {8, 40, 0.20},
	"claude-mythos-5-2": {8, 40, 0.20},
	"claude-fable-5-1":  {10, 50, 0.25},
	"claude-mythos-5-1": {10, 50, 0.25},
	"claude-fable-5":    {10, 50, 1},
	"claude-mythos-5":   {10, 50, 1},
	"claude-opus-5-6":   {4, 20, 0.20},
	"claude-opus-5-5":   {4, 20, 0.20},
	"claude-opus-5":     {5, 25, 0.50},
	"claude-opus-4-8":   {5, 25, 0.50},
	"claude-opus-4-7":   {5, 25, 0.50},
	"claude-opus-4-6":   {5, 25, 0.50},
	"claude-opus-4-5":   {5, 25, 0.50},
	"claude-sonnet-5-6": {2, 10, 0.10},
	"claude-sonnet-5-5": {2, 10, 0.10},
	"claude-sonnet-5":   {2, 10, 0.20},
	"claude-sonnet-4-6": {3, 15, 0.30},
	"claude-haiku-5-5":  {0.10, 0.50, 0.01},
	"claude-haiku-4-5":  {1, 5, 0.10},
}

const (
	cacheWrite5mFactor = 1.25 // of the input price
	cacheWrite1hFactor = 2.0  // of the input price
	fastModeFactor     = 2.0  // on every token price, for each model that has fast mode
	usInferenceFactor  = 1.1  // on every token price
	webSearchPrice     = 0.01 // USD per search

	// Haiku 5.5 charges more for a request whose whole prompt, cached parts
	// included, is over a threshold. No other listed model does.
	longPromptModel  = "claude-haiku-5-5"
	longPromptTokens = 100_000
	longPromptFactor = 5.0
)

// tokenUsage is the usage block of one response.
type tokenUsage struct {
	Input         float64 `json:"input_tokens"`
	Output        float64 `json:"output_tokens"`
	CacheRead     float64 `json:"cache_read_input_tokens"`
	CacheWrite    float64 `json:"cache_creation_input_tokens"`
	CacheCreation struct {
		OneHour float64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
	ServerToolUse struct {
		WebSearches float64 `json:"web_search_requests"`
	} `json:"server_tool_use"`
	Speed        string `json:"speed"`
	InferenceGeo string `json:"inference_geo"`
}

// modelSuffix is what a model ID may carry after the name the price list uses:
// a release date, or a context size in brackets.
var modelSuffix = regexp.MustCompile(`(-\d{8})?(\[[^\]]*\])?$`)

// responseCost is what one response costs at API prices; ok is false for a
// model without a known price.
func responseCost(model string, u tokenUsage) (usd float64, ok bool) {
	model = modelSuffix.ReplaceAllString(model, "")
	price, ok := modelPrices[model]
	if !ok {
		return 0, false
	}
	factor := 1.0
	if u.Speed == "fast" {
		factor *= fastModeFactor
	}
	if u.InferenceGeo == "us" {
		factor *= usInferenceFactor
	}
	if model == longPromptModel && u.Input+u.CacheRead+u.CacheWrite > longPromptTokens {
		factor *= longPromptFactor
	}
	tokens := u.Input*price.input +
		u.Output*price.output +
		u.CacheRead*price.cacheRead +
		(u.CacheWrite-u.CacheCreation.OneHour)*price.input*cacheWrite5mFactor +
		u.CacheCreation.OneHour*price.input*cacheWrite1hFactor
	return tokens*factor/1e6 + u.ServerToolUse.WebSearches*webSearchPrice, true
}

// apiCost is the usage inside one limit's window at API prices.
type apiCost struct {
	USD float64 `json:"usd"`
	// Partial says a model without a known price was used too, so the real
	// amount is higher.
	Partial bool `json:"partial,omitempty"`
}

// costMeter adds up the responses in one environment's transcripts. It belongs
// to the profile's update worker and is not safe for concurrent use.
type costMeter struct {
	dir string // holds the transcripts, in any depth of subdirectories
	// read is how far each transcript has been read. They only grow, so after
	// the first scan a pass reads just what was added.
	read map[string]int64
	// responses are the ones of the past week by message ID. A transcript
	// repeats a response's usage on a line for each of its content blocks, and
	// resuming or forking a session copies earlier responses to another file.
	responses map[string]pricedResponse
	unpriced  map[string]bool // models already logged as having no price
	logf      func(format string, args ...any)
}

type pricedResponse struct {
	at     time.Time
	model  string
	usd    float64
	priced bool
}

func newCostMeter(p profile, logf func(string, ...any)) *costMeter {
	return &costMeter{
		dir:       filepath.Join(p.configDir(), "projects"),
		responses: make(map[string]pricedResponse),
		unpriced:  make(map[string]bool),
		logf:      logf,
	}
}

// started reports whether a scan has been done. The first one reads every
// transcript touched in the past week, which can be gigabytes.
func (c *costMeter) started() bool { return c.read != nil }

// scan reads what was added to the transcripts since the last one.
func (c *costMeter) scan(now time.Time) error {
	oldest := now.Add(-weeklyWindow)
	maps.DeleteFunc(c.responses, func(_ string, r pricedResponse) bool { return r.at.Before(oldest) })

	// The directory itself may be a symlink, which WalkDir would not enter.
	root, err := filepath.EvalSymlinks(c.dir)
	if err != nil {
		return err
	}
	read := make(map[string]int64)
	var failed error
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || filepath.Ext(path) != ".jsonl" {
			return nil // a file or directory that went away during the walk
		}
		info, err := entry.Info()
		if err != nil {
			return nil
		}
		from := c.read[path]
		if info.Size() < from {
			from = 0 // rewritten; what is read twice is recognized by its ID
		}
		if info.Size() > from && info.ModTime().After(oldest) {
			if from, err = c.readTranscript(path, from, oldest); err != nil {
				failed = err
			}
		}
		read[path] = from
		return nil
	})
	c.read = read
	return errors.Join(err, failed)
}

// readTranscript reads a transcript's complete lines from an offset on, and
// returns the offset after the last one.
func (c *costMeter) readTranscript(path string, from int64, oldest time.Time) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return from, err
	}
	defer f.Close()
	if _, err := f.Seek(from, io.SeekStart); err != nil {
		return from, err
	}
	r := bufio.NewReaderSize(f, 256<<10)
	var line []byte // reused: a line holding an image runs to megabytes
	for {
		part, err := r.ReadSlice('\n')
		line = append(line, part...)
		switch err {
		case nil:
			from += int64(len(line))
			c.addLine(line, oldest)
			line = line[:0]
		case bufio.ErrBufferFull:
		case io.EOF:
			return from, nil // a line still being written is read next time
		default:
			return from, err
		}
	}
}

var (
	assistantMark = []byte(`"type":"assistant"`)
	usageMark     = []byte(`"usage":`)
)

// addLine counts a transcript line if it is a response. Most lines are not,
// and decoding only those that may be is what keeps the first scan short.
func (c *costMeter) addLine(line []byte, oldest time.Time) {
	if !bytes.Contains(line, assistantMark) || !bytes.Contains(line, usageMark) {
		return
	}
	var entry struct {
		Type      string    `json:"type"`
		Timestamp time.Time `json:"timestamp"`
		Message   struct {
			ID    string     `json:"id"`
			Model string     `json:"model"`
			Usage tokenUsage `json:"usage"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &entry) != nil || entry.Type != "assistant" || entry.Timestamp.Before(oldest) {
		return
	}
	msg := entry.Message
	if msg.ID == "" || msg.Usage == (tokenUsage{Speed: msg.Usage.Speed, InferenceGeo: msg.Usage.InferenceGeo}) {
		return // an error message Claude Code wrote itself, not a response
	}
	usd, priced := responseCost(msg.Model, msg.Usage)
	if !priced && !c.unpriced[msg.Model] {
		c.unpriced[msg.Model] = true
		c.logf("No API price known for model %q; amounts that include it are marked with +", msg.Model)
	}
	if seen, ok := c.responses[msg.ID]; ok && seen.usd >= usd {
		return
	}
	c.responses[msg.ID] = pricedResponse{at: entry.Timestamp, model: msg.Model, usd: usd, priced: priced}
}

// amounts is the cost inside each limit's window, by row key. A limit whose
// window or scope the transcripts cannot tell has none.
func (c *costMeter) amounts(limits []LimitEntry) map[string]apiCost {
	amounts := make(map[string]apiCost)
	for _, entry := range limits {
		start, ok := windowStart(entry)
		if !ok {
			continue
		}
		var sum apiCost
		for _, r := range c.responses {
			if r.at.Before(start) || !inScope(r.model, entry.Scope) {
				continue
			}
			sum.USD += r.usd
			sum.Partial = sum.Partial || !r.priced
		}
		amounts[limitKey(entry)] = sum
	}
	return amounts
}

// windowStart is when the window a limit counts over began. A limit with
// nothing to reset has no window open.
func windowStart(entry LimitEntry) (time.Time, bool) {
	if entry.ResetsAt.IsZero() {
		return time.Time{}, false
	}
	switch entry.Kind {
	case kindSession:
		return entry.ResetsAt.Add(-sessionWindow), true
	case kindWeeklyAll, kindWeeklyScoped:
		return entry.ResetsAt.Add(-weeklyWindow), scopeKnown(entry)
	}
	return time.Time{}, false
}

// scopeKnown reports whether a transcript says if a response is in the
// entry's scope: it names the model, not the surface.
func scopeKnown(entry LimitEntry) bool {
	return entry.Kind != kindWeeklyScoped || (entry.Scope != nil && entry.Scope.Model != nil && entry.Scope.Model.DisplayName != "")
}

// inScope matches a model ID with a scope's display name: "Fable" covers
// claude-fable-5-2, "Opus 5.6" only claude-opus-5-6.
func inScope(model string, scope *LimitScope) bool {
	if scope == nil || scope.Model == nil {
		return true
	}
	words := strings.FieldsFunc(strings.ToLower(scope.Model.DisplayName), func(r rune) bool { return r == ' ' || r == '.' })
	parts := strings.Split(model, "-")
	for i := range parts {
		if len(parts)-i >= len(words) && slices.Equal(parts[i:i+len(words)], words) {
			return true
		}
	}
	return false
}
