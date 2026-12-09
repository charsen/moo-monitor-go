package slowquery

import (
	"crypto/md5"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"gitee.com/charsen/moo-monitor-go/mask"
)

var ErrInput = errors.New("invalid slow-query input")
var ErrConfiguration = errors.New("invalid slow-query configuration")
var sqlSpace = regexp.MustCompile(`[\t\n\f\r\x0b ]+`)
var sqlPlaceholders = regexp.MustCompile(`\(\s*\?(\s*,\s*\?)*\s*\)`)
var sqlNumbers = regexp.MustCompile(`\b[0-9]+\b`)

type Builder struct {
	config    Config
	masker    *mask.Masker
	threshold float64
}

func New(config Config) (*Builder, error) {
	threshold := float64(100)
	if config.ThresholdMillis != nil {
		threshold = *config.ThresholdMillis
	}
	if math.IsNaN(threshold) || math.IsInf(threshold, 0) || threshold < 0 || threshold >= math.Exp2(63) || !utf8.ValidString(config.BasePath) || !utf8.ValidString(config.Env) || !utf8.ValidString(config.Project) {
		return nil, ErrConfiguration
	}
	for _, pattern := range config.SkipPatterns {
		if !utf8.ValidString(pattern) {
			return nil, ErrConfiguration
		}
	}
	masker, err := mask.New(config.MaskKeys)
	if err != nil {
		return nil, ErrConfiguration
	}
	config.SkipPatterns = append([]string(nil), config.SkipPatterns...)
	config.MaskKeys = append([]string(nil), config.MaskKeys...)
	return &Builder{config: config, masker: masker, threshold: threshold}, nil
}
func (b *Builder) Accept(input Input) (bool, error) {
	if !b.config.Enabled {
		return false, nil
	}
	if err := validateInput(input); err != nil {
		return false, err
	}
	if input.TookMillis < b.threshold {
		return false, nil
	}
	for _, pattern := range b.config.SkipPatterns {
		if pattern != "" && strings.Contains(input.Raw, pattern) {
			return false, nil
		}
	}
	if _, err := renderedSQL(input); err != nil {
		return false, err
	}
	return true, nil
}
func normalizeSQL(raw string) string {
	result := sqlSpace.ReplaceAllString(raw, " ")
	result = sqlPlaceholders.ReplaceAllString(result, "(?)")
	result = sqlNumbers.ReplaceAllString(result, "N")
	if len(result) > 8192 {
		result = result[:8192]
	}
	return strings.Trim(result, " \t\n\r\x00\x0b")
}
func (b *Builder) relative(file string) string {
	if b.config.BasePath == "" {
		return file
	}
	base := strings.TrimRight(b.config.BasePath, "/")
	if strings.HasPrefix(file, base) {
		return strings.TrimLeft(file[len(base):], "/")
	}
	return file
}
func (b *Builder) Hash(input Input) string {
	identity := fmt.Sprintf("%s:%d|%s", b.relative(input.File), input.Line, normalizeSQL(input.Raw))
	return fmt.Sprintf("%x", md5.Sum([]byte(identity)))[:12]
}
func validateInput(input Input) error {
	if !utf8.ValidString(input.Raw) || !utf8.ValidString(input.File) || !utf8.ValidString(input.TraceID) || !utf8.ValidString(input.SpanID) || !utf8.ValidString(input.System) || !utf8.ValidString(input.Operation) || !utf8.ValidString(input.Collection) || input.Line < 0 || input.TookMillis < 0 || math.IsNaN(input.TookMillis) || math.IsInf(input.TookMillis, 0) {
		return ErrInput
	}
	for _, value := range []*string{input.Connection, input.Request.URL, input.Request.IP, input.Request.UserID, input.Request.UserName} {
		if value != nil && !utf8.ValidString(*value) {
			return ErrInput
		}
	}
	if !utf8.ValidString(input.Request.Method) {
		return ErrInput
	}
	return nil
}
func capSQL(text string) string {
	if utf8.RuneCountInString(text) <= 4096 {
		return text
	}
	return string([]rune(text)[:4096]) + "…"
}
func (b *Builder) prepare(input Input, now time.Time) (*Record, error) {
	if err := validateInput(input); err != nil {
		return nil, err
	}
	last, err := renderedSQL(input)
	if err != nil || !utf8.ValidString(last) {
		return nil, ErrInput
	}
	sql, err := b.SanitizeStoredSQL(input.Raw, last)
	if err != nil {
		return nil, err
	}
	request := input.Request
	if request.Method == "" {
		request.Method = "CLI"
	}
	if request.URL != nil {
		text := b.masker.MaskURL(*request.URL)
		request.URL = &text
	}
	copyValue := func(value *string) *string {
		if value == nil {
			return nil
		}
		text := *value
		return &text
	}
	request.IP = copyValue(request.IP)
	request.UserID = copyValue(request.UserID)
	request.UserName = copyValue(request.UserName)
	connection := copyValue(input.Connection)
	iso := timestamp(now)
	meta := map[string]any{}
	if input.TraceID != "" {
		meta["trace_id"] = input.TraceID
	}
	if input.SpanID != "" {
		meta["span_id"] = input.SpanID
	}
	if input.System != "" {
		meta["db.system"] = input.System
	}
	if input.Operation != "" {
		meta["db.operation"] = input.Operation
	}
	if input.Collection != "" {
		meta["db.collection"] = input.Collection
	}
	if len(meta) == 0 {
		meta = nil
	}
	return &Record{LastSeen: iso, SQL: sql, Took: Took{LastMillis: roundMillis(input.TookMillis), MaxMillis: roundMillis(input.TookMillis), ThresholdMillis: int64(b.threshold)}, At: At{File: b.relative(input.File), Line: input.Line, Connection: connection}, Context: Context{Env: b.config.Env, Project: b.config.Project, OccurredAt: iso}, Request: request, Meta: meta}, nil
}
func (b *Builder) Build(input Input, now time.Time) (*Record, error) {
	record, err := b.prepare(input, now)
	if err != nil {
		return nil, err
	}
	record.Hash = b.Hash(input)
	record.FirstSeen = record.LastSeen
	record.Count = 1
	record.Status = "open"
	record.Daily = Daily{Date: now.Format("2006-01-02"), Count: 1}
	return record, nil
}
func (b *Builder) Refresh(existing Record, input Input, now time.Time, overflow int64) (*Record, error) {
	extra := max(int64(0), overflow)
	if existing.Count < 1 || extra == math.MaxInt64 || existing.Count > math.MaxInt64-1-extra || existing.Daily.Count < 1 || existing.Daily.Date == now.Format("2006-01-02") && existing.Daily.Count == math.MaxInt64 {
		return nil, ErrInput
	}
	latest, err := b.prepare(input, now)
	if err != nil {
		return nil, err
	}
	existing.LastSeen = latest.LastSeen
	existing.Count += 1 + extra
	existing.SQL.Last = latest.SQL.Last
	existing.SQL.LastBytes = latest.SQL.LastBytes
	existing.Took.LastMillis = latest.Took.LastMillis
	existing.Took.MaxMillis = max(existing.Took.MaxMillis, latest.Took.LastMillis)
	existing.At = latest.At
	existing.Context = latest.Context
	existing.Request = latest.Request
	if latest.Meta != nil {
		// Keep the latest sampled trace as the record's correlation hint; the
		// hash still aggregates every occurrence of the same SQL shape. Merge
		// rather than replace so buffer-owned updated_at survives a refresh.
		if existing.Meta == nil {
			existing.Meta = latest.Meta
		} else {
			for key, value := range latest.Meta {
				existing.Meta[key] = value
			}
		}
	}
	if existing.Daily.Date == now.Format("2006-01-02") {
		existing.Daily.Count++
	} else {
		existing.Daily = Daily{Date: now.Format("2006-01-02"), Count: 1}
	}
	return &existing, nil
}

// SanitizeStoredSQL applies the same storage policy to native queries and imported text.
// RawBytes keeps the original prepared SQL length before masking/truncation;
// LastBytes keeps the masked but not yet truncated rendered SQL length, matching
// the PHP recorder contract (raw_bytes and last_bytes describe the source text).
func (b *Builder) SanitizeStoredSQL(raw, last string) (SQL, error) {
	if !utf8.ValidString(raw) || !utf8.ValidString(last) {
		return SQL{}, ErrInput
	}
	// PHP's SqlSlowRecorder::strLen uses mb_strlen when available; count
	// characters rather than UTF-8 bytes so raw_bytes/last_bytes match the
	// legacy contract for multibyte SQL.
	rawBytes := int64(utf8.RuneCountInString(raw))
	maskedRaw := b.masker.MaskSecrets(b.masker.MaskSensitiveSQL(raw))
	maskedLast := b.masker.MaskSecrets(b.masker.MaskSensitiveSQL(last))
	return SQL{Raw: capSQL(maskedRaw), Last: capSQL(maskedLast), RawBytes: rawBytes, LastBytes: int64(utf8.RuneCountInString(maskedLast))}, nil
}

// MaxRenderedSQLBytes bounds an explicitly rendered display before masking/capping.
const MaxRenderedSQLBytes = 4 << 20

func renderedSQL(input Input) (string, error) {
	if input.RenderedSQL == nil {
		return fillBindings(input.Raw, input.Bindings)
	}
	if len(input.Bindings) != 0 || len(*input.RenderedSQL) == 0 || len(*input.RenderedSQL) > MaxRenderedSQLBytes || !utf8.ValidString(*input.RenderedSQL) {
		return "", ErrInput
	}
	return *input.RenderedSQL, nil
}
