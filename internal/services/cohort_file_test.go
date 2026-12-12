package services_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/services"
)

func writeCohortFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cohort.txt")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func TestReadCohortFile_ReturnsIDsAsWrittenInFileOrder(t *testing.T) {
	path := writeCohortFile(t, "pat-alpha-7f3\nPatient/pat-bravo-9c1\npat.charlie-2\n")

	ids, err := services.ReadCohortFile(path)

	require.NoError(t, err)
	assert.Equal(t, []string{"pat-alpha-7f3", "Patient/pat-bravo-9c1", "pat.charlie-2"}, ids)
}

func TestReadCohortFile_TrimsWhiteSpaceAndCRLFAndSkipsBlankLines(t *testing.T) {
	path := writeCohortFile(t, "  pat-alpha-7f3 \r\n\r\n\t\n\tPatient/pat-bravo-9c1\t\r\n   \npat-delta-4e8")

	ids, err := services.ReadCohortFile(path)

	require.NoError(t, err)
	assert.Equal(t, []string{"pat-alpha-7f3", "Patient/pat-bravo-9c1", "pat-delta-4e8"}, ids)
}

func TestReadCohortFile_RejectsInvalidLinesWithPhysicalLineNumber(t *testing.T) {
	longID := strings.Repeat("x", 65)
	cases := []struct {
		name    string
		content string
		line    string
		secret  string
	}{
		{"malformed line after blank line", "pat-alpha-7f3\n\nbad id zz9\n", "line 3", "zz9"},
		{"group reference", "Group/grp-zz9\n", "line 1", "grp-zz9"},
		{"empty id after prefix", "pat-alpha-7f3\nPatient/\n", "line 2", "pat-alpha-7f3"},
		{"id of 65 characters", "\n\n" + longID + "\n", "line 3", longID},
		{"invalid character", "pat_zz9\n", "line 1", "pat_zz9"},
		{"lower case prefix", "patient/pat-zz9\n", "line 1", "pat-zz9"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeCohortFile(t, tc.content)

			ids, err := services.ReadCohortFile(path)

			require.Error(t, err)
			assert.Nil(t, ids)
			assert.Contains(t, err.Error(), path)
			assert.Contains(t, err.Error(), tc.line+" is not a patient ID")
			assert.NotContains(t, err.Error(), tc.secret)
		})
	}
}

func TestReadCohortFile_RejectsRepeatedIDsAndNamesBothLines(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{"bare and bare", "pat-alpha-7f3\npat-bravo-9c1\n\npat-alpha-7f3\n", "line 4 repeats the patient ID of line 1"},
		{"bare and prefixed", "pat-bravo-9c1\npat-alpha-7f3\nPatient/pat-alpha-7f3\n", "line 3 repeats the patient ID of line 2"},
		{"prefixed and bare", "Patient/pat-alpha-7f3\npat-alpha-7f3\n", "line 2 repeats the patient ID of line 1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeCohortFile(t, tc.content)

			ids, err := services.ReadCohortFile(path)

			require.Error(t, err)
			assert.Nil(t, ids)
			assert.Contains(t, err.Error(), path)
			assert.Contains(t, err.Error(), tc.want)
			assert.NotContains(t, err.Error(), "pat-alpha-7f3")
		})
	}
}

func TestReadCohortFile_RejectsFileWithoutPatientID(t *testing.T) {
	for name, content := range map[string]string{
		"empty file":       "",
		"only blank lines": "\n  \n\t\r\n\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := writeCohortFile(t, content)

			ids, err := services.ReadCohortFile(path)

			require.Error(t, err)
			assert.Nil(t, ids)
			assert.Contains(t, err.Error(), path)
			assert.Contains(t, err.Error(), "contains no patient ID")
		})
	}
}

func TestReadCohortFile_ReportsMissingFileWithPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "absent.txt")

	ids, err := services.ReadCohortFile(path)

	require.Error(t, err)
	assert.Nil(t, ids)
	assert.ErrorIs(t, err, os.ErrNotExist)
	assert.Contains(t, err.Error(), path)
}

func TestReadCohortFile_RejectsVeryLongLineWithLineNumber(t *testing.T) {
	path := writeCohortFile(t, "pat-alpha-7f3\n"+strings.Repeat("y", 200*1024)+"\n")

	ids, err := services.ReadCohortFile(path)

	require.Error(t, err)
	assert.Nil(t, ids)
	assert.Contains(t, err.Error(), "line 2 is not a patient ID")
	assert.NotContains(t, err.Error(), "yyyy")
	assert.NotContains(t, err.Error(), "pat-alpha-7f3")
}

func TestReadCohortFile_AcceptsIDsOfOneAndOf64Characters(t *testing.T) {
	longest := strings.Repeat("z", 64)
	path := writeCohortFile(t, "q\nPatient/"+longest+"\n")

	ids, err := services.ReadCohortFile(path)

	require.NoError(t, err)
	assert.Equal(t, []string{"q", "Patient/" + longest}, ids)
}

const utf8BOM = "\xEF\xBB\xBF"

func TestParseCohort_IgnoresByteOrderMarkAtStartOfFile(t *testing.T) {
	for name, content := range map[string]string{
		"LF":   "pat-alpha-7f3\nPatient/pat-bravo-9c1\n",
		"CRLF": "pat-alpha-7f3\r\nPatient/pat-bravo-9c1\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			want, err := services.ParseCohort([]byte(content))
			require.NoError(t, err)

			ids, err := services.ParseCohort([]byte(utf8BOM + content))

			require.NoError(t, err)
			assert.Equal(t, want, ids)
			assert.Equal(t, "pat-alpha-7f3", ids[0])
		})
	}
}

func TestParseCohort_RejectsByteOrderMarkWithoutPatientID(t *testing.T) {
	for name, content := range map[string]string{
		"only BOM":            utf8BOM,
		"BOM and blank lines": utf8BOM + "\n \r\n\t\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := services.ParseCohort([]byte(content))

			require.Error(t, err)
			assert.Contains(t, err.Error(), "no patient ID")
		})
	}
}

func TestParseCohort_RejectsByteOrderMarkThatIsNotFirstInFile(t *testing.T) {
	for name, tc := range map[string]struct {
		content string
		line    string
	}{
		"BOM at start of line 2": {"pat-alpha-7f3\n" + utf8BOM + "pat-bravo-9c1\n", "line 2 "},
		"second BOM":             {utf8BOM + utf8BOM + "pat-alpha-7f3\n", "line 1 "},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := services.ParseCohort([]byte(tc.content))

			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.line+"is not a patient ID")
		})
	}
}
