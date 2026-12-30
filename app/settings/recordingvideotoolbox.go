package settings

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// VideoToolbox is Apple's hardware encoder. It is only available in FFmpeg
// builds compiled with --enable-videotoolbox (such as the bundled macOS
// jellyfin-ffmpeg binaries) and only on Apple Silicon for constant quality
// (-q:v) encoding.

var videoToolboxH264Profiles = []string{
	"baseline",
	"main",
	"high",
	"constrained_baseline",
	"constrained_high",
}

var videoToolboxHEVCProfiles = []string{
	"main",
}

type h264VideoToolboxSettings struct {
	RateControl       string `combo:"abr|Average Bitrate (ABR),cbr|CBR,cq|Constant Quality"`
	Bitrate           string `showif:"RateControl=abr,cbr"`
	Quality           int    `string:"true" min:"1" max:"100" showif:"RateControl=cq" tooltip:"1 (lowest quality) to 100 (highest quality)"`
	Profile           string `combo:"auto|Auto,baseline|Baseline,main|Main,high|High,constrained_baseline|Constrained Baseline,constrained_high|Constrained High"`
	AdditionalOptions string
}

func (s *h264VideoToolboxSettings) GenerateFFmpegArgs() (ret []string, err error) {
	ret, err = videoToolboxCommon(s.RateControl, s.Bitrate, s.Quality)
	if err != nil {
		return nil, err
	}

	ret, err = videoToolboxProfile(ret, s.Profile, videoToolboxH264Profiles)
	if err != nil {
		return nil, err
	}

	return parseCustomOptions(ret, s.AdditionalOptions), nil
}

type hevcVideoToolboxSettings struct {
	RateControl       string `combo:"abr|Average Bitrate (ABR),cbr|CBR,cq|Constant Quality"`
	Bitrate           string `showif:"RateControl=abr,cbr"`
	Quality           int    `string:"true" min:"1" max:"100" showif:"RateControl=cq" tooltip:"1 (lowest quality) to 100 (highest quality)"`
	Profile           string `combo:"auto|Auto,main|Main"`
	AdditionalOptions string
}

func (s *hevcVideoToolboxSettings) GenerateFFmpegArgs() (ret []string, err error) {
	ret, err = videoToolboxCommon(s.RateControl, s.Bitrate, s.Quality)
	if err != nil {
		return nil, err
	}

	ret, err = videoToolboxProfile(ret, s.Profile, videoToolboxHEVCProfiles)
	if err != nil {
		return nil, err
	}

	return parseCustomOptions(ret, s.AdditionalOptions), nil
}

func videoToolboxCommon(rateControl, bitrate string, quality int) (ret []string, err error) {
	rateControl = strings.ToLower(strings.TrimSpace(rateControl))
	bitrate = strings.TrimSpace(bitrate)

	switch rateControl {
	case "abr":
		if bitrate == "" {
			return nil, fmt.Errorf("bitrate must not be empty")
		}

		ret = append(ret, "-b:v", bitrate)
	case "cbr":
		if bitrate == "" {
			return nil, fmt.Errorf("bitrate must not be empty")
		}

		// constant_bit_rate requires macOS 13 or newer. On systems or encoder
		// configurations where the property is unsupported, ffmpeg's
		// videotoolbox encoder logs "-constant_bit_rate true is not supported by
		// the encoder." and fails instead of silently falling back to average
		// bitrate. The flag is kept so a CBR selection never silently degrades
		// to ABR.
		ret = append(ret, "-b:v", bitrate, "-constant_bit_rate", "1")
	case "cq":
		if quality < 1 || quality > 100 {
			return nil, fmt.Errorf("quality parameter out of range [1-100]")
		}

		ret = append(ret, "-q:v", strconv.Itoa(quality))
	default:
		return nil, fmt.Errorf("invalid rate control value: %s", rateControl)
	}

	return
}

func videoToolboxProfile(ret []string, profile string, allowed []string) ([]string, error) {
	p := strings.ToLower(strings.TrimSpace(profile))
	if p == "" || p == "auto" {
		return ret, nil
	}

	if !slices.Contains(allowed, p) {
		return nil, fmt.Errorf("invalid profile: %s", profile)
	}

	return append(ret, "-profile:v", p), nil
}
