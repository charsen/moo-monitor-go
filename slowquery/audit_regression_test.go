package slowquery

import (
	"testing"
	"unicode/utf8"
)

func TestSanitizeStoredSQLCountsMultibyteCharacters(t *testing.T) {
	builder, err := New(Config{Enabled: true, MaskKeys: []string{"token"}})
	if err != nil {
		t.Fatal(err)
	}
	raw := "select * from t where note = '中文日志' and id = ?"
	last := "select * from t where note = '中文日志' and id = 7"
	sql, err := builder.SanitizeStoredSQL(raw, last)
	if err != nil {
		t.Fatal(err)
	}
	if sql.RawBytes != int64(utf8.RuneCountInString(raw)) {
		t.Fatalf("raw_bytes = %d, want %d", sql.RawBytes, utf8.RuneCountInString(raw))
	}
	if sql.LastBytes != int64(utf8.RuneCountInString(sql.Last)) {
		t.Fatalf("last_bytes = %d, want %d", sql.LastBytes, utf8.RuneCountInString(sql.Last))
	}
}
