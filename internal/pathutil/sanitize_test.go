package pathutil

import "testing"

func TestSanitize(t *testing.T) {
	for _, tc := range []struct{ input, segment, filename string }{
		{"", "unknown", "file"},
		{".", "unknown", "file"},
		{"\x00", "unknown", "file"},
		{"\x00 \x01", "unknown", "file"},
		{"\x00.\x01", "unknown", "file"},
		{"..", "_", "_"},
		{" ../a/b:c@d ", "__a_b_c_d", "__a_b_c_d"},
		{"a\\b#c?d*e<f>g|h", "a_b_c_d_e_f_g_h", "a_b_c_d_e_f_g_h"},
		{"\x00foo\t\n\r\x07bar\x7f\u0085", "foobar", "foobar"},
		{" résumé 1.pdf ", "résumé 1.pdf", "résumé 1.pdf"},
	} {
		if got := SanitizeSegment(tc.input); got != tc.segment {
			t.Errorf("SanitizeSegment(%q) = %q, want %q", tc.input, got, tc.segment)
		}
		if got := SanitizeFilename(tc.input); got != tc.filename {
			t.Errorf("SanitizeFilename(%q) = %q, want %q", tc.input, got, tc.filename)
		}
	}
}
