package db

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValidateTaskNameAccepts(t *testing.T) {
	cases := []string{
		"a", "task1", "my_task", "task.name", "TASK-1", "MyTask.2024",
		"a1", "period.mid.dot", "dash-sep", "under_score",
		// Unicode letters and digits are first-class citizens now.
		"中文",           // pure CJK
		"定时备份数据库",      // longer CJK phrase
		"备份-db2",       // mixed CJK + ASCII
		"café",         // accented Latin
		"задача-1",     // Cyrillic
		"nightly-数据同步", // mixed long form
		"٣stages",      // Arabic-Indic digit first
	}
	for _, name := range cases {
		assert.NoError(t, ValidateTaskName(name), "ValidateTaskName(%q)", name)
	}
}

func TestValidateTaskNameRejects(t *testing.T) {
	cases := []string{
		"",        // empty
		".",       // traversal
		"..",      // traversal
		".hidden", // leading dot
		"task.",   // trailing dot (Windows-invalid file name)
		"../evil", // traversal
		"a/b",     // path separator (unix)
		`a\b`,     // path separator (windows)
		"a b",     // whitespace
		"任务 名",    // whitespace inside a Unicode name
		"a:b",     // drive separator / reserved char on Windows
		"con",     // Windows reserved device
		"CON",     // case-insensitive
		"con.txt", // classic device form
		"nul",     // Windows reserved device
		"lpt1",    // Windows reserved device
		"com9",    // Windows reserved device
		"-lead",   // must start with letter/digit
		"_lead",   // must start with letter/digit
		"emoji🙂",  // emoji are symbols, not letters
		"🙂",       // emoji alone
		"50%折扣",   // '%' breaks URL path building
		"has*spl", // shell metacharacter
		"has?spl", // glob metacharacter
	}
	for _, name := range cases {
		assert.Error(t, ValidateTaskName(name), "ValidateTaskName(%q) should fail", name)
	}
}

func TestValidateTaskNameAllowsCOM10(t *testing.T) {
	assert.NoError(t, ValidateTaskName("com10"))
	assert.NoError(t, ValidateTaskName("lpt10"))
}

func TestValidateTaskNameLength(t *testing.T) {
	long := strings.Repeat("a", maxTaskNameLen)
	assert.NoError(t, ValidateTaskName(long))

	tooLong := strings.Repeat("a", maxTaskNameLen+1)
	assert.Error(t, ValidateTaskName(tooLong))
}

// TestValidateTaskNameLengthCountsBytes pins the byte-based budget: UTF-8
// names are legal but a Chinese character costs 3 bytes, so the same 128-byte
// ceiling fits only ~42 CJK characters — the limit that actually protects
// filesystem NAME_MAX.
func TestValidateTaskNameLengthCountsBytes(t *testing.T) {
	fits := strings.Repeat("备", maxTaskNameLen/3) // 42 CJK chars = 126 bytes
	assert.NoError(t, ValidateTaskName(fits))

	tooLong := strings.Repeat("备", maxTaskNameLen/3+1) // 43 CJK chars = 129 bytes
	assert.Error(t, ValidateTaskName(tooLong))
}
