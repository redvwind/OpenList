package scraper

import "testing"

func TestPickEndpointPrefersItemVideoType(t *testing.T) {
	cases := []struct {
		name     string
		filename string
		video    string
		want     string
	}{
		{"plain filename with tv VideoType", "The.Show.mkv", "tv", "tv"},
		{"SxxExx filename with movie VideoType", "Some.Movie.S01E01.mkv", "movie", "movie"},
		{"SxxExx filename with empty VideoType", "Some.Show.S01E01.mkv", "", "tv"},
		{"plain filename with empty VideoType", "Some.Movie.mkv", "", "movie"},
		{"tv VideoType is case and whitespace tolerant", "The.Show.mkv", "  TV  ", "tv"},
		{"movie VideoType is case and whitespace tolerant", "Some.Show.S01E01.mkv", " Movie ", "movie"},
		{"unrecognized VideoType falls back to filename hint", "Some.Show.S01E01.mkv", "special", "tv"},
		{"unrecognized VideoType with plain filename", "Some.Movie.mkv", "special", "movie"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := pickEndpoint(c.filename, c.video); got != c.want {
				t.Errorf("pickEndpoint(%q, %q) = %q, want %q", c.filename, c.video, got, c.want)
			}
		})
	}
}
