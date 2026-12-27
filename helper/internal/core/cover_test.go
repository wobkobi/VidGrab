package core

import (
	"image"
	"image/color"
	"image/jpeg"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// fill paints r of img in c.
func fill(img *image.RGBA, r image.Rectangle, c color.RGBA) {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			img.SetRGBA(x, y, c)
		}
	}
}

// noise paints r of img with random colours, standing in for a photo.
func noise(img *image.RGBA, r image.Rectangle, rng *rand.Rand) {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(rng.IntN(256)), uint8(rng.IntN(256)), uint8(rng.IntN(256)), 255})
		}
	}
}

// jpegRoundTrip passes img through JPEG, for the noise and ringing a real thumbnail has.
func jpegRoundTrip(t *testing.T, img image.Image) image.Image {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.jpg")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(f, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	f.Close()
	f, _ = os.Open(path)
	defer f.Close()
	out, err := jpeg.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSquareCoverRect(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	pad := color.RGBA{86, 27, 21, 255}
	black := color.RGBA{0, 0, 0, 255}
	// slack is how far each edge may land from the art's: white noise rings a whole JPEG
	// block (16 px) past its edge, where a real picture's smooth edge stays within a pixel or two
	near := func(got, want image.Rectangle, slack int) bool {
		d := func(a, b int) bool { return a-b <= slack && b-a <= slack }
		return d(got.Min.X, want.Min.X) && d(got.Min.Y, want.Min.Y) && d(got.Max.X, want.Max.X) && d(got.Max.Y, want.Max.Y) &&
			got.Dx() == got.Dy()
	}

	// maxresdefault: the art fills the height, filler at the sides
	art := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	fill(art, art.Bounds(), pad)
	noise(art, image.Rect(280, 0, 1000, 720), rng)

	// hqdefault: the 16:9 frame is letterboxed into 4:3 with black bars
	hq := image.NewRGBA(image.Rect(0, 0, 480, 360))
	fill(hq, hq.Bounds(), black)
	fill(hq, image.Rect(0, 45, 480, 315), pad)
	noise(hq, image.Rect(105, 45, 375, 315), rng)

	frame := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	noise(frame, frame.Bounds(), rng)

	// An old 4:3 video, pillarboxed: bars, but the picture inside is not square
	pillar := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	fill(pillar, pillar.Bounds(), black)
	noise(pillar, image.Rect(160, 0, 1120, 720), rng)

	square := image.NewRGBA(image.Rect(0, 0, 720, 720))
	noise(square, square.Bounds(), rng)

	// Minimalist art: a white background with an object off-centre, which is flat inside the
	// art and must not shrink the square
	plain := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	fill(plain, plain.Bounds(), pad)
	fill(plain, image.Rect(280, 0, 1000, 720), color.RGBA{250, 250, 250, 255})
	noise(plain, image.Rect(300, 260, 700, 660), rng)

	// A dark music video: a performer off to one side of a black frame
	dark := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	fill(dark, dark.Bounds(), black)
	noise(dark, image.Rect(96, 144, 528, 576), rng)

	blank := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	fill(blank, blank.Bounds(), pad)

	cases := []struct {
		name  string
		img   image.Image
		want  image.Rectangle
		ok    bool
		slack int
	}{
		{"art track", art, image.Rect(280, 0, 1000, 720), true, 4},
		{"letterboxed art track", hq, image.Rect(105, 45, 375, 315), true, 16},
		{"art on a plain background", plain, image.Rect(280, 0, 1000, 720), true, 4},
		{"music video frame", frame, image.Rectangle{}, false, 0},
		{"dark music video", dark, image.Rectangle{}, false, 0},
		{"pillarboxed 4:3", pillar, image.Rectangle{}, false, 0},
		{"already square", square, image.Rectangle{}, false, 0},
		{"one colour", blank, image.Rectangle{}, false, 0},
	}
	for _, c := range cases {
		got, ok := SquareCoverRect(jpegRoundTrip(t, c.img))
		if ok != c.ok || (ok && !near(got, c.want, c.slack)) {
			t.Errorf("%s: got %v %v, want %v %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestCropCoverFile(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, img image.Image) string {
		path := filepath.Join(dir, name)
		f, _ := os.Create(path)
		defer f.Close()
		if err := jpeg.Encode(f, img, nil); err != nil {
			t.Fatal(err)
		}
		return path
	}
	rng := rand.New(rand.NewPCG(3, 4))
	art := image.NewRGBA(image.Rect(0, 0, 640, 360))
	fill(art, art.Bounds(), color.RGBA{20, 60, 120, 255})
	noise(art, image.Rect(140, 0, 500, 360), rng)
	frame := image.NewRGBA(image.Rect(0, 0, 640, 360))
	noise(frame, frame.Bounds(), rng)

	out := filepath.Join(dir, "out.jpg")
	cropped, err := CropCoverFile(write("art.jpg", art), out)
	if err != nil || !cropped {
		t.Fatalf("art: cropped %v, %v", cropped, err)
	}
	f, _ := os.Open(out)
	cfg, err := jpeg.DecodeConfig(f)
	f.Close()
	if err != nil || cfg.Width != cfg.Height || cfg.Width < 350 {
		t.Errorf("crop is %dx%d (%v)", cfg.Width, cfg.Height, err)
	}

	os.Remove(out)
	if cropped, err := CropCoverFile(write("frame.jpg", frame), out); err != nil || cropped {
		t.Errorf("frame: cropped %v, %v", cropped, err)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("a cover left as it is still wrote a crop")
	}
	if _, err := CropCoverFile(filepath.Join(dir, "missing.jpg"), out); err == nil {
		t.Error("a missing cover gave no error")
	}
}

func TestCoverReplaceArgs(t *testing.T) {
	mp3 := CoverReplaceArgs("ffmpeg", "a.mp3", "c.jpg", "o.mp3")
	for _, want := range [][]string{{"-map", "0:a"}, {"-map", "1:v"}, {"-c", "copy"}, {"-map_metadata", "0"},
		{"-disposition:v:0", "attached_pic"}, {"-id3v2_version", "4"}, {"-write_id3v1", "1"}, {"-f", "mp3"}} {
		i := slices.Index(mp3, want[0])
		for i >= 0 && mp3[i+1] != want[1] {
			if j := slices.Index(mp3[i+1:], want[0]); j >= 0 {
				i += 1 + j
			} else {
				i = -1
			}
		}
		if i < 0 {
			t.Errorf("MP3 command lacks %v: %q", want, mp3)
		}
	}
	if mp3[len(mp3)-1] != "o.mp3" {
		t.Errorf("MP3 command does not end with the output: %q", mp3)
	}
	m4a := CoverReplaceArgs("ffmpeg", "a.m4a", "c.jpg", "o.m4a")
	if slices.Contains(m4a, "-id3v2_version") || slices.Contains(m4a, "-write_id3v1") || !slices.Contains(m4a, "ipod") ||
		!slices.Contains(m4a, "+faststart") {
		t.Errorf("M4A command %q", m4a)
	}
}
