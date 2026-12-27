package core

import (
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
)

// Cover art: YouTube's thumbnail for a YouTube Music track ("Art Track") is the square album
// art centred on a 16:9 frame, padded with flat colour; a music video's thumbnail is a real
// 16:9 frame. An audio file's cover is cropped to the art only in the first case, so a
// video's picture never loses its sides.

// A row or column counts as filler when at least coverFlatShare of its pixels are within
// coverFlatTolerance (0-255, each colour channel) of its median colour. JPEG leaves a little
// noise in a flat area, and the share lets a few blended pixels through where a letterbox
// bar meets the side filler.
const (
	coverFlatTolerance = 12
	coverFlatShare     = 0.97
)

// coverMinFiller is the fewest flat columns each side of the square must have, beyond the
// block of ringing next to the art, for the cover to count as art on filler.
const coverMinFiller = 8

// SquareCoverRect returns the part of a cover to keep: the album art of a thumbnail that is
// square art centred on flat filler, as a YouTube Music track's is. ok is false when the
// cover should stay as it is, which includes every thumbnail that is a real video frame.
//
// It checks one candidate rather than searching, so it can only ever cut filler:
//  1. Rows that are flat across the whole width are a letterbox (YouTube's 4:3 thumbnail
//     sizes put the 16:9 frame between black bars), and the rest is the frame.
//  2. The square is the frame's height, centred across the thumbnail and on the frame. It
//     grows to the width of the detail inside the frame when that is wider, so art whose own
//     background matches the filler (an album cover on black) is never cut. Flat areas inside
//     the art never shrink it.
//  3. Every column left and right of the square, past one JPEG block of ringing at the art's
//     edge, must be flat, with at least coverMinFiller of them on each side.
//
// A music video's frame has picture outside the centre square, so step 3 rejects it, and a
// pillarboxed 4:3 video has picture between its bars and the square.
func SquareCoverRect(img image.Image) (rect image.Rectangle, ok bool) {
	full := img.Bounds()
	frame := trimRows(img, full)
	if 2*frame.Dy() < full.Dy() {
		return image.Rectangle{}, false
	}
	detail := trimCols(img, frame)
	side := min(max(frame.Dy(), detail.Dx()), full.Dx(), full.Dy())
	centre := image.Rect(full.Min.X, frame.Min.Y, full.Max.X, frame.Max.Y)
	rect = squareAt(full, centre, side)
	rows := image.Rect(rect.Min.X, frame.Min.Y, rect.Max.X, frame.Max.Y)
	left, right := rect.Min.X-coverEdgeSkip, rect.Max.X+coverEdgeSkip
	if left-full.Min.X < coverMinFiller || full.Max.X-right < coverMinFiller {
		return image.Rectangle{}, false
	}
	from, to := inset(rows.Min.Y, rows.Max.Y)
	for x := full.Min.X; x < left; x++ {
		if !flatLine(img, from, to, x, false) {
			return image.Rectangle{}, false
		}
	}
	for x := right; x < full.Max.X; x++ {
		if !flatLine(img, from, to, x, false) {
			return image.Rectangle{}, false
		}
	}
	return rect, true
}

// squareAt is the side x side square centred on box, moved to lie inside full.
func squareAt(full, box image.Rectangle, side int) image.Rectangle {
	x := (box.Min.X+box.Max.X)/2 - side/2
	y := (box.Min.Y+box.Max.Y)/2 - side/2
	x = max(full.Min.X, min(x, full.Max.X-side))
	y = max(full.Min.Y, min(y, full.Max.Y-side))
	return image.Rect(x, y, x+side, y+side)
}

// coverEdgeSkip is how many pixels at each end of a line flatLine leaves out, as long as
// the line is over four times that: one JPEG colour block, which ringing from the border
// at that end (a letterbox bar meeting the side filler, or the art) can reach into.
const coverEdgeSkip = 16

// inset is from..to without coverEdgeSkip at each end, or as it is when that is too short.
func inset(from, to int) (int, int) {
	if to-from > 4*coverEdgeSkip {
		return from + coverEdgeSkip, to - coverEdgeSkip
	}
	return from, to
}

// trimRows drops flat rows from the top and bottom of box, judging each across box's width.
func trimRows(img image.Image, box image.Rectangle) image.Rectangle {
	from, to := inset(box.Min.X, box.Max.X)
	for box.Dy() > 0 && flatLine(img, from, to, box.Min.Y, true) {
		box.Min.Y++
	}
	for box.Dy() > 0 && flatLine(img, from, to, box.Max.Y-1, true) {
		box.Max.Y--
	}
	return box
}

// trimCols drops flat columns from the left and right of box, judging each across box's height.
func trimCols(img image.Image, box image.Rectangle) image.Rectangle {
	from, to := inset(box.Min.Y, box.Max.Y)
	for box.Dx() > 0 && flatLine(img, from, to, box.Min.X, false) {
		box.Min.X++
	}
	for box.Dx() > 0 && flatLine(img, from, to, box.Max.X-1, false) {
		box.Max.X--
	}
	return box
}

// flatLine reports whether the pixels from..to-1 of row at (or of column at, when row is
// false) are one colour, as the coverFlat constants describe.
func flatLine(img image.Image, from, to, at int, row bool) bool {
	n := to - from
	if n <= 0 {
		return false
	}
	pixels := make([][3]uint8, n)
	var hist [3][256]int
	for i := range pixels {
		x, y := from+i, at
		if !row {
			x, y = at, from+i
		}
		r, g, b, _ := img.At(x, y).RGBA()
		pixels[i] = [3]uint8{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8)}
		for c, v := range pixels[i] {
			hist[c][v]++
		}
	}
	var median [3]int
	for c := range hist {
		for seen := 0; seen*2 < n; median[c]++ {
			seen += hist[c][median[c]]
		}
		median[c]--
	}
	near := 0
	for _, p := range pixels {
		if abs(int(p[0])-median[0]) <= coverFlatTolerance && abs(int(p[1])-median[1]) <= coverFlatTolerance &&
			abs(int(p[2])-median[2]) <= coverFlatTolerance {
			near++
		}
	}
	return float64(near) >= coverFlatShare*float64(n)
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// coverQuality is the JPEG quality a cropped cover is saved at: the cover has already been
// through JPEG once, so more only adds size (a 720 px Art Track cover is about 110 KB).
const coverQuality = 85

// CropCoverFile crops the JPEG at src to its album art (SquareCoverRect) and saves the crop
// as a JPEG at dst. cropped is false, with nothing written, when the cover should stay as it is.
func CropCoverFile(src, dst string) (cropped bool, err error) {
	in, err := os.Open(src)
	if err != nil {
		return false, err
	}
	img, err := jpeg.Decode(in)
	in.Close()
	if err != nil {
		return false, fmt.Errorf("decode cover: %w", err)
	}
	rect, ok := SquareCoverRect(img)
	if !ok {
		return false, nil
	}
	sub, ok := img.(interface {
		SubImage(image.Rectangle) image.Image
	})
	if !ok {
		return false, fmt.Errorf("cover image %T can't be cropped", img)
	}
	out, err := os.Create(dst)
	if err != nil {
		return false, err
	}
	err = jpeg.Encode(out, sub.SubImage(rect), &jpeg.Options{Quality: coverQuality})
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dst)
		return false, err
	}
	return true, nil
}

// CoverExtractArgs returns the ffmpeg command that copies the cover embedded in audio, as it
// is, to the JPEG output. -update 1 writes output as one file, so a "%" in its name is never
// read as a frame-number pattern.
func CoverExtractArgs(ffmpeg, audio, output string) []string {
	return []string{ffmpeg, "-hide_banner", "-nostdin", "-loglevel", "error", "-y", "-i", audio,
		"-map", "0:v:0", "-c", "copy", "-frames:v", "1", "-f", "image2", "-update", "1", output}
}

// CoverReplaceArgs returns the ffmpeg command that copies audio to output with its cover
// swapped for the JPEG cover, the sound and tags kept as they are. The muxer follows audio's
// extension. The cover's title and comment are the ones yt-dlp's EmbedThumbnail writes. An
// MP3 keeps the tag layout metadataArgs gives it: ID3v2.4 plus the ID3v1 copy Explorer reads
// the comment from. An M4A keeps yt-dlp's +faststart, which puts the index at the front.
func CoverReplaceArgs(ffmpeg, audio, cover, output string) []string {
	args := []string{ffmpeg, "-hide_banner", "-nostdin", "-loglevel", "error", "-y", "-i", audio, "-i", cover,
		"-map", "0:a", "-map", "1:v", "-c", "copy", "-map_metadata", "0",
		"-metadata:s:v", "title=Album cover", "-metadata:s:v", "comment=Cover (front)",
		"-disposition:v:0", "attached_pic"}
	if strings.EqualFold(filepath.Ext(audio), ".mp3") {
		args = append(args, "-id3v2_version", "4", "-write_id3v1", "1", "-f", "mp3")
	} else {
		args = append(args, "-movflags", "+faststart", "-f", "ipod")
	}
	return append(args, output)
}
