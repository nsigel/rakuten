// Package challenge implements the proof-of-work solver and static device
// fingerprint payload used during account sign-in.
package challenge

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/bits"
	randv2 "math/rand/v2"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/nsigel/rakuten/internal/errkind"
)

const (
	CTypeEmpty         = 0
	PowCT127           = 127
	PowCT128           = 128
	PowCT129           = 129
	PowCandidateLength = 16

	powAlphabet      = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	powMaxIterations = 50_000_000

	murmurC1 uint64 = 0x87c37b91114253d5
	murmurC2 uint64 = 0x4cf5ad432745937f
)

// defaultRatJSON is the precomputed Android Chrome device fingerprint payload
// (with FingerprintJS v3.4.2 MurmurHash3 x64 128 hashes).
var defaultRatJSON = json.RawMessage(`{"hash":"ab0a911e7a86a1ea718fdb1bff0766a9","components":{"fonts":{"value":["Droid Sans Mono","Noto Color Emoji","Noto Emoji","Noto Naskh Arabic","Noto Naskh Arabic UI","Noto Sans Adlam","Noto Sans Adlam Unjoined","Noto Sans Armenian","Noto Sans Balinese","Noto Sans Bamum","Noto Sans Batak","Noto Sans Bengali","Noto Sans Buginese","Noto Sans Buhid","Noto Sans Canadian Aboriginal","Noto Sans Chakma","Noto Sans Cham","Noto Sans Cherokee","Noto Sans Coptic","Noto Sans Devanagari","Noto Sans Ethiopic","Noto Sans Georgian","Noto Sans Gujarati","Noto Sans Gurmukhi","Noto Sans Hebrew","Noto Sans Javanese","Noto Sans Kannada","Noto Sans Kayah Li","Noto Sans Khmer","Noto Sans Lao","Noto Sans Lepcha","Noto Sans Limbu","Noto Sans Lisu","Noto Sans Meetei Mayek","Noto Sans Mongolian","Noto Sans Myanmar","Noto Sans New Tai Lue","Noto Sans NKo","Noto Sans Ol Chiki","Noto Sans Oriya","Noto Sans Osage","Noto Sans Sinhala","Noto Sans Sundanese","Noto Sans Syriac","Noto Sans Tagalog","Noto Sans Tagbanwa","Noto Sans Tai Le","Noto Sans Tai Tham","Noto Sans Tamil","Noto Sans Telugu","Noto Sans Thaana","Noto Sans Thai","Noto Sans Tibetan","Noto Sans Tifinagh","Noto Sans Vai","Noto Sans Yi","Noto Serif Armenian","Noto Serif Bengali","Noto Serif Devanagari","Noto Serif Gujarati"],"duration":46},"domBlockers":{"duration":42},"fontPreferences":{"value":{"default":147.5625,"apple":147.5625,"serif":147.5625,"sans":144.015625,"mono":133.0625,"min":9.234375,"system":146.09375},"duration":44},"audio":{"value":124.0434748024636,"duration":2},"screenFrame":{"value":[0,0,0,0],"duration":0},"osCpu":{"duration":0},"languages":{"value":[["ja-JP"],["en-US"]],"duration":0},"colorDepth":{"value":24,"duration":0},"deviceMemory":{"value":8,"duration":0},"screenResolution":{"value":[412,915],"duration":0},"hardwareConcurrency":{"value":8,"duration":0},"timezone":{"value":"Asia/Tokyo","duration":7},"sessionStorage":{"value":true,"duration":0},"localStorage":{"value":true,"duration":0},"indexedDB":{"value":true,"duration":0},"openDatabase":{"value":false,"duration":0},"cpuClass":{"duration":0},"platform":{"value":"Linux aarch64","duration":0},"plugins":{"value":[{"name":"Chrome PDF Viewer","description":"Portable Document Format","mimeTypes":[{"type":"application/pdf","suffixes":"pdf"}]},{"name":"Chrome PDF Viewer","description":"Portable Document Format","mimeTypes":[{"type":"text/pdf","suffixes":"pdf"}]},{"name":"Chromium PDF Viewer","description":"Portable Document Format","mimeTypes":[{"type":"application/pdf","suffixes":"pdf"}]},{"name":"Microsoft Edge PDF Viewer","description":"Portable Document Format","mimeTypes":[{"type":"application/pdf","suffixes":"pdf"}]},{"name":"WebKit built-in PDF","description":"Portable Document Format","mimeTypes":[{"type":"application/pdf","suffixes":"pdf"}]}],"duration":0},"touchSupport":{"value":{"maxTouchPoints":5,"touchEvent":true,"touchStart":true},"duration":0},"vendor":{"value":"Google Inc.","duration":0},"vendorFlavors":{"value":["chrome"],"duration":0},"cookiesEnabled":{"value":true,"duration":0},"colorGamut":{"value":"srgb","duration":1},"invertedColors":{"duration":0},"forcedColors":{"value":false,"duration":0},"monochrome":{"value":0,"duration":0},"contrast":{"value":0,"duration":0},"reducedMotion":{"value":false,"duration":0},"hdr":{"value":false,"duration":0},"math":{"value":{"acos":1.4473588658278522,"acosh":709.889355822726,"acoshPf":355.291251501643,"asin":0.12343746096704435,"asinh":0.881373587019543,"asinhPf":0.8813735870195429,"atanh":0.5493061443340549,"atanhPf":0.5493061443340549,"atan":0.4636476090008061,"sin":0.8178819121159085,"sinh":1.1752011936438014,"sinhPf":2.534342107873324,"cos":-0.8390715290095377,"cosh":1.5430806348152437,"coshPf":1.5430806348152437,"tan":-1.4214488238747245,"tanh":0.7615941559557649,"tanhPf":0.7615941559557649,"exp":2.718281828459045,"expm1":1.7182818284590453,"expm1Pf":1.718281828459045,"log1p":2.3978952727983707,"log1pPf":2.3978952727983707,"powPI":1.9275814160560206e-50},"duration":0},"videoCard":{"value":{"vendor":"Google Inc. (Android)","renderer":"ANGLE (Android, Adreno (TM) 740, OpenGL ES 3.2)"},"duration":16},"pdfViewerEnabled":{"value":true,"duration":0},"architecture":{"value":127,"duration":0},"C_webRTC":{"value":{"mediaDevices":[{"kind":"audioinput"},{"kind":"audiooutput"},{"kind":"videoinput"}],"mediaCapabilities":{"audio":[{"channels":1,"mimeType":"audio/opus","clockRates":[48000]},{"channels":2,"mimeType":"audio/ISAC","clockRates":[16000,32000]}],"video":[{"mimeType":"video/VP8","clockRates":[90000]},{"mimeType":"video/rtx","clockRates":[90000]},{"mimeType":"video/ulpfec","clockRates":[90000]},{"mimeType":"video/flexfec-03","clockRates":[90000]},{"mimeType":"video/H264","clockRates":[90000]}]}},"duration":233},"C_codecs":{"value":["video/mp4; codecs=\"avc1.42E01E\"","video/mp4; codecs=\"avc1.58A01E\"","video/mp4; codecs=\"avc1.4D401E\"","video/mp4; codecs=\"avc1.640028\"","video/mp4; codecs=\"hev1.1.6.L93.B0\"","video/mp4; codecs=\"hvc1.1.6.L93.B0\"","video/mp4; codecs=\"av01.0.01M.08\"","video/webm; codecs=\"vp8\"","video/webm; codecs=\"vp9\"","video/webm; codecs=\"av01.0.01M.08\"","audio/mp4; codecs=\"mp4a.40.2\"","audio/mp4; codecs=\"mp4a.40.5\"","audio/mp4; codecs=\"mp4a.67\"","audio/mp4; codecs=\"opus\"","audio/mp4; codecs=\"flac\"","audio/webm; codecs=\"opus\"","audio/webm; codecs=\"vorbis\""],"duration":0},"C_sensors":{"value":{"hasOrientationApi":true,"hasAccelerometerApi":true,"hasOrientationChanged":false,"hasAccelerationChanged":false},"duration":310}},"hashesOther":{"hashHardware":"2a6633d10f50dd10421104d5cc53f898"}}`)

type Challenge struct {
	PageType string
	MData    string
	Token    string
	CType    int
	CID      string
}

type CData struct {
	Status int `json:"status"`
	Body   struct {
		Status string `json:"status"`
		Result struct {
			CID   string `json:"cid"`
			CType int    `json:"ctype"`
			TS    string `json:"ts"`
		} `json:"result"`
	} `json:"body"`
}

func IsPowCType(ctype int) bool {
	return ctype == PowCT127 || ctype == PowCT128 || ctype == PowCT129
}

func TypeName(ctype int) string {
	switch ctype {
	case 0:
		return "empty"
	case 1, 3, 7, 15:
		return "captcha"
	case 31, 63:
		return "viber"
	case 127, 128, 129:
		return "pow"
	case 255, 511:
		return "sms"
	case 4095:
		return "combined"
	case 8191:
		return "honeypot"
	case 16383:
		return "blocked"
	default:
		return "unknown"
	}
}

func PowMurmurHash128(input string, seed uint32) string {
	var h1, h2 uint64
	if isASCII(input) {
		h1, h2 = murmurHash128Raw(input, seed)
	} else {
		units := utf16.Encode([]rune(input))
		lowBytes := make([]byte, len(units))
		for i, u := range units {
			lowBytes[i] = byte(u)
		}
		h1, h2 = murmurHash128Raw(lowBytes, seed)
	}
	var out [16]byte
	binary.BigEndian.PutUint64(out[0:8], h1)
	binary.BigEndian.PutUint64(out[8:16], h2)
	return hex.EncodeToString(out[:])
}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func powMurmurHash128Block16(b [PowCandidateLength]byte, seed uint32) (uint64, uint64) {
	h1, h2 := uint64(seed), uint64(seed)
	k1 := bits.RotateLeft64(binary.LittleEndian.Uint64(b[0:8])*murmurC1, 31) * murmurC2
	h1 ^= k1
	h1 = bits.RotateLeft64(h1, 27) + h2
	h1 = h1*5 + 0x52dce729

	k2 := bits.RotateLeft64(binary.LittleEndian.Uint64(b[8:16])*murmurC2, 33) * murmurC1
	h2 ^= k2
	h2 = bits.RotateLeft64(h2, 31) + h1
	h2 = h2*5 + 0x38495ab5

	return murmurFinalize(h1, h2, PowCandidateLength)
}

func murmurHash128Raw[T ~string | ~[]byte](data T, seed uint32) (uint64, uint64) {
	n := len(data)
	blockCount := n / 16
	h1, h2 := uint64(seed), uint64(seed)

	for b := range blockCount {
		l := b * 16
		k1 := uint64(data[l]) | uint64(data[l+1])<<8 | uint64(data[l+2])<<16 | uint64(data[l+3])<<24 |
			uint64(data[l+4])<<32 | uint64(data[l+5])<<40 | uint64(data[l+6])<<48 | uint64(data[l+7])<<56
		k2 := uint64(data[l+8]) | uint64(data[l+9])<<8 | uint64(data[l+10])<<16 | uint64(data[l+11])<<24 |
			uint64(data[l+12])<<32 | uint64(data[l+13])<<40 | uint64(data[l+14])<<48 | uint64(data[l+15])<<56

		k1 = bits.RotateLeft64(k1*murmurC1, 31) * murmurC2
		h1 ^= k1
		h1 = bits.RotateLeft64(h1, 27) + h2
		h1 = h1*5 + 0x52dce729

		k2 = bits.RotateLeft64(k2*murmurC2, 33) * murmurC1
		h2 ^= k2
		h2 = bits.RotateLeft64(h2, 31) + h1
		h2 = h2*5 + 0x38495ab5
	}

	tail := data[blockCount*16:]
	switch len(tail) {
	case 9:
		h2 ^= bits.RotateLeft64(uint64(tail[8])*murmurC2, 33) * murmurC1
	case 1:
		h1 ^= bits.RotateLeft64(uint64(tail[0])*murmurC1, 31) * murmurC2
	}
	return murmurFinalize(h1, h2, uint64(n))
}

func murmurFinalize(h1, h2, length uint64) (uint64, uint64) {
	h1 ^= length
	h2 ^= length
	h1 += h2
	h2 += h1
	h1 = fmix64(h1)
	h2 = fmix64(h2)
	h1 += h2
	h2 += h1
	return h1, h2
}

func fmix64(k uint64) uint64 {
	k ^= k >> 33
	k *= 0xff51afd7ed558ccd
	k ^= k >> 33
	k *= 0xc4ceb9fe1a85ec53
	k ^= k >> 33
	return k
}

type PowChallenge struct {
	Mask string `json:"mask"`
	Key  string `json:"key"`
	Seed uint32 `json:"seed"`
}

type powMask struct {
	want1, want2   uint64
	shift1, shift2 uint
	hasSecond      bool
}

func parsePowMask(mask string) (powMask, error) {
	if len(mask) == 0 || len(mask) > 32 {
		return powMask{}, fmt.Errorf("invalid challenge mask length")
	}
	parseNib := func(c byte) (byte, bool) {
		switch {
		case c >= '0' && c <= '9':
			return c - '0', true
		case c >= 'a' && c <= 'f':
			return c - 'a' + 10, true
		default:
			return 0, false
		}
	}
	var m powMask
	n1 := min(len(mask), 16)
	for i := range n1 {
		nib, ok := parseNib(mask[i])
		if !ok {
			return powMask{}, fmt.Errorf("invalid challenge mask")
		}
		m.want1 = (m.want1 << 4) | uint64(nib)
	}
	m.shift1 = uint(64 - 4*n1)
	if len(mask) > 16 {
		m.hasSecond = true
		n2 := len(mask) - 16
		for i := range n2 {
			nib, ok := parseNib(mask[16+i])
			if !ok {
				return powMask{}, fmt.Errorf("invalid challenge mask")
			}
			m.want2 = (m.want2 << 4) | uint64(nib)
		}
		m.shift2 = uint(64 - 4*n2)
	}
	return m, nil
}

func SolvePow(ctx context.Context, ch PowChallenge, rng *randv2.Rand) (string, error) {
	if ch.Key == "" || ch.Mask == "" || !isASCII(ch.Key) || len(ch.Key) >= PowCandidateLength {
		return "", fmt.Errorf("invalid challenge puzzle")
	}
	mask, err := parsePowMask(ch.Mask)
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	nonceStart := len(ch.Key)
	var candidate [PowCandidateLength]byte
	copy(candidate[:], ch.Key)
	const alphabetLen = uint64(len(powAlphabet))

	for iterations := 1; ; iterations++ {
		if iterations&4095 == 0 {
			if err := ctx.Err(); err != nil {
				return "", err
			}
		}
		i := nonceStart
		for ; i+1 < PowCandidateLength; i += 2 {
			r := rng.Uint64()
			candidate[i] = powAlphabet[(uint64(uint32(r))*alphabetLen)>>32]
			candidate[i+1] = powAlphabet[(uint64(r>>32)*alphabetLen)>>32]
		}
		if i < PowCandidateLength {
			candidate[i] = powAlphabet[rng.IntN(len(powAlphabet))]
		}
		h1, h2 := powMurmurHash128Block16(candidate, ch.Seed)
		if h1>>mask.shift1 == mask.want1 && (!mask.hasSecond || h2>>mask.shift2 == mask.want2) {
			return string(candidate[:]), nil
		}
		if iterations == powMaxIterations {
			return "", fmt.Errorf("verification puzzle timed out")
		}
	}
}

type bioCounters struct {
	KP        int   `json:"kp"`
	MC        int   `json:"mc"`
	MM        int   `json:"mm"`
	StartTime int64 `json:"start_time"`
	TS        int   `json:"ts"`
}

type Session struct {
	bio    bioCounters
	bioRaw json.RawMessage
}

func NewSession(startTimeMS int64) *Session {
	bio := bioCounters{
		KP:        24 + int(startTimeMS%11),
		MC:        4,
		MM:        12 + int(startTimeMS%7),
		StartTime: startTimeMS,
		TS:        2,
	}
	bioRaw, _ := MarshalCompactJSON(bio)
	return &Session{bio: bio, bioRaw: bioRaw}
}

func (s *Session) RatJSON() json.RawMessage { return defaultRatJSON }
func (s *Session) BioJSON() json.RawMessage { return s.bioRaw }

func (s *Session) Solve(ctx context.Context, ch Challenge) (string, error) {
	if ch.CType == CTypeEmpty {
		return "", nil
	}
	if !IsPowCType(ch.CType) {
		return "", &errkind.VerificationError{Kind: TypeName(ch.CType)}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var mdata struct {
		Body PowChallenge `json:"body"`
	}
	if err := json.Unmarshal([]byte(ch.MData), &mdata); err != nil {
		return "", fmt.Errorf("invalid verification payload")
	}
	if mdata.Body.Mask == "" || mdata.Body.Key == "" {
		return "", fmt.Errorf("incomplete verification payload")
	}
	cres, err := SolvePow(ctx, mdata.Body, newChallengeRNG())
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(PowMurmurHash128(cres, mdata.Body.Seed), mdata.Body.Mask) {
		return "", fmt.Errorf("verification check failed")
	}
	return cres, nil
}

func (s *Session) TelemetryPush(cid string) json.RawMessage {
	if cid == "" {
		return nil
	}
	raw, _ := MarshalCompactJSON(struct {
		CID  string      `json:"cid"`
		Bio  bioCounters `json:"bio"`
		BotD struct {
			IsBot   bool   `json:"isBot"`
			BotType string `json:"botType"`
		} `json:"botd"`
	}{CID: cid, Bio: s.bio})
	return raw
}

func MarshalCompactJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func newChallengeRNG() *randv2.Rand {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		now := uint64(time.Now().UnixNano())
		return randv2.New(randv2.NewPCG(now, now^0x9e3779b97f4a7c15))
	}
	return randv2.New(randv2.NewPCG(
		binary.LittleEndian.Uint64(b[0:8]),
		binary.LittleEndian.Uint64(b[8:16]),
	))
}
