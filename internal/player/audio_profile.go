package player

import "strings"

// Supported audio DSP / mastering profiles applied live via mpv's af property.
const (
	AudioProfileStudio   = "studio"
	AudioProfileDirect   = "direct"
	AudioProfilePunch    = "punch"
	AudioProfileBass     = "bass"
	AudioProfileVocal    = "vocal"
	AudioProfileAcoustic = "acoustic"
)

var audioProfileOrder = []string{
	AudioProfileStudio,
	AudioProfileDirect,
	AudioProfilePunch,
	AudioProfileBass,
	AudioProfileVocal,
	AudioProfileAcoustic,
}

// AudioProfileOrder returns the ordered list of built-in audio profile keys.
func AudioProfileOrder() []string {
	out := make([]string, len(audioProfileOrder))
	copy(out, audioProfileOrder)
	return out
}

// NormalizeAudioProfile normalizes raw into a supported audio profile key,
// defaulting to AudioProfileStudio ("studio").
func NormalizeAudioProfile(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case AudioProfileDirect, "flat", "off", "bitperfect":
		return AudioProfileDirect
	case AudioProfilePunch, "rock", "vallenato":
		return AudioProfilePunch
	case AudioProfileBass, "bassboost":
		return AudioProfileBass
	case AudioProfileVocal, "podcast", "voice":
		return AudioProfileVocal
	case AudioProfileAcoustic, "harman":
		return AudioProfileAcoustic
	case AudioProfileStudio, "hifi", "hi-fi", "":
		return AudioProfileStudio
	default:
		return AudioProfileStudio
	}
}

// AudioProfileFilter returns the ffmpeg/lavfi filter chain for mpv's --af / af property.
// AudioProfileDirect returns "" for an untouched bit-pure Opus 48 kHz signal path.
func AudioProfileFilter(profile string) string {
	switch NormalizeAudioProfile(profile) {
	case AudioProfileDirect:
		return ""
	case AudioProfilePunch:
		return "lavfi=[equalizer=f=65:t=q:w=1.2:g=3.5,equalizer=f=160:t=q:w=1.4:g=2.0,equalizer=f=3200:t=q:w=1.3:g=2.5,equalizer=f=10000:t=q:w=1.0:g=3.0,alimiter=limit=0.95:attack=5:release=50:level=false]"
	case AudioProfileBass:
		return "lavfi=[equalizer=f=55:t=q:w=1.1:g=5.5,equalizer=f=120:t=q:w=1.3:g=3.5,equalizer=f=250:t=q:w=1.5:g=-1.5,alimiter=limit=0.95:attack=5:release=50:level=false]"
	case AudioProfileVocal:
		return "lavfi=[highpass=f=80,equalizer=f=250:t=q:w=1.4:g=-2.0,equalizer=f=2800:t=q:w=1.2:g=3.5,equalizer=f=6000:t=q:w=1.2:g=2.0,dynaudnorm=f=150:g=15:p=0.92:m=6.0,alimiter=limit=0.95:level=false]"
	case AudioProfileAcoustic:
		return "lavfi=[equalizer=f=80:t=q:w=1.2:g=2.0,equalizer=f=400:t=q:w=1.5:g=-1.0,equalizer=f=3500:t=q:w=1.4:g=2.0,equalizer=f=12000:t=q:w=1.0:g=2.5,alimiter=limit=0.95:level=false]"
	default: // AudioProfileStudio: real-time streaming loudness leveling + anti-clipping limiter
		return "lavfi=[dynaudnorm=f=150:g=15:p=0.92:m=6.0:s=12.0,alimiter=limit=0.95:attack=5:release=50:level=false]"
	}
}
