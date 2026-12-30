package ffmpeg

import "testing"

func TestParseFFmpegEncoders(t *testing.T) {
	base := `Encoders:
 V..... = Video
 A..... = Audio
 ------
 V....D libx264              libx264 H.264 / AVC / MPEG-4 AVC / MPEG-4 part 10 (codec h264)
 A....D aac                  AAC (Advanced Audio Coding)
`

	t.Run("case insensitive match", func(t *testing.T) {
		v, a := parseFFmpegEncoders(base, "LIBX264", "AAC")
		if !v || !a {
			t.Fatalf("parseFFmpegEncoders = (%v, %v), want (true, true)", v, a)
		}
	})

	t.Run("separator as last line does not panic", func(t *testing.T) {
		v, a := parseFFmpegEncoders("Encoders:\n------", "libx264", "aac")
		if v || a {
			t.Fatalf("parseFFmpegEncoders = (%v, %v), want (false, false)", v, a)
		}
	})

	t.Run("last encoder without trailing newline", func(t *testing.T) {
		v, a := parseFFmpegEncoders("------\nV....D libx264 libx264\nA....D aac AAC", "libx264", "aac")
		if !v || !a {
			t.Fatalf("parseFFmpegEncoders = (%v, %v), want (true, true)", v, a)
		}
	})

	t.Run("experimental encoders are skipped", func(t *testing.T) {
		out := "------\nV..X.. libx264 experimental\nA..X.. aac experimental"
		v, a := parseFFmpegEncoders(out, "libx264", "aac")
		if v || a {
			t.Fatalf("parseFFmpegEncoders = (%v, %v), want (false, false)", v, a)
		}
	})

	t.Run("malformed and short lines are skipped", func(t *testing.T) {
		out := "------\n\nbad\nV...\nVx\nA....D aac AAC"
		v, a := parseFFmpegEncoders(out, "libx264", "aac")
		if v || !a {
			t.Fatalf("parseFFmpegEncoders = (%v, %v), want (false, true)", v, a)
		}
	})

	t.Run("missing encoders", func(t *testing.T) {
		v, a := parseFFmpegEncoders(base, "nonexistent", "nonexistent")
		if v || a {
			t.Fatalf("parseFFmpegEncoders = (%v, %v), want (false, false)", v, a)
		}
	})

	t.Run("missing separator returns false", func(t *testing.T) {
		out := "Encoders:\n V..... libx264 Video\n A..... aac Audio\n"
		v, a := parseFFmpegEncoders(out, "libx264", "aac")
		if v || a {
			t.Fatalf("parseFFmpegEncoders without separator = (%v, %v), want (false, false)", v, a)
		}
	})

	t.Run("multiple spaces and tabs", func(t *testing.T) {
		out := "------\n V....D   libx264\tH.264\n A....D\t\taac   AAC\n"
		v, a := parseFFmpegEncoders(out, "libx264", "aac")
		if !v || !a {
			t.Fatalf("parseFFmpegEncoders with extra whitespace = (%v, %v), want (true, true)", v, a)
		}
	})
}
