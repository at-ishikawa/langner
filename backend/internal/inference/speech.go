package inference

import (
	"context"
	"encoding/binary"
	"fmt"
	"strings"
)

// SpeechRequest asks for one word (an etymology root such as "facere") to be
// spoken in its source language.
type SpeechRequest struct {
	Language string // e.g. "Latin", "Greek"; may be empty
	Text     string
}

// Speech is generated pronunciation audio and what generated it.
type Speech struct {
	Audio    []byte
	MimeType string // e.g. "audio/mpeg", "audio/wav"
	Provider string
	Model    string
	Voice    string
}

// Speaker generates pronunciation audio. It is a capability separate from
// Client: Client is the chat-grading surface every provider shares through the
// OpenAI-compatible endpoint, while speech uses each provider's own audio API.
type Speaker interface {
	Speak(ctx context.Context, req SpeechRequest) (Speech, error)
}

// SpeakerResolver resolves the Speaker backed by one user's own provider
// credentials, like ClientResolver does for grading. A user with no credential
// resolves to ErrNoCredential.
type SpeakerResolver interface {
	ResolveSpeaker(ctx context.Context, userID int64) (Speaker, error)
}

type staticSpeakerResolver struct {
	speaker Speaker
}

// StaticSpeakerResolver wraps a single speaker as a SpeakerResolver (the mock
// mode and tests). A nil speaker resolves to ErrNoCredential.
func StaticSpeakerResolver(speaker Speaker) SpeakerResolver {
	return staticSpeakerResolver{speaker: speaker}
}

func (r staticSpeakerResolver) ResolveSpeaker(context.Context, int64) (Speaker, error) {
	if r.speaker == nil {
		return nil, ErrNoCredential
	}
	return r.speaker, nil
}

// PronunciationInstruction tells a speech model how to say a word of language:
// restored classical pronunciation for Latin, reconstructed Ancient Greek for
// Greek, and a natural native pronunciation for any other language. The model
// must say only the word.
func PronunciationInstruction(language string) string {
	const only = " Say only the word itself, once, with nothing before or after it."
	switch strings.ToLower(strings.TrimSpace(language)) {
	case "latin":
		return "Pronounce this Latin word in the restored classical Latin pronunciation, naturally and clearly, as an expert Latinist would." + only
	case "greek", "ancient greek":
		return "Pronounce this Ancient Greek word in the reconstructed Ancient (Attic) Greek pronunciation, naturally and clearly, as an expert classicist would — not in Modern Greek." + only
	case "":
		return "Pronounce this word naturally and clearly in its own language." + only
	default:
		return fmt.Sprintf("Pronounce this %s word naturally and clearly, as a native %s speaker would.", language, language) + only
	}
}

// WAVFromPCM16 wraps raw mono signed 16-bit little-endian PCM samples in a
// RIFF/WAVE header so a browser can play them.
func WAVFromPCM16(pcm []byte, sampleRate int) []byte {
	const (
		channels      = 1
		bitsPerSample = 16
		headerSize    = 44
	)
	blockAlign := channels * bitsPerSample / 8
	out := make([]byte, headerSize+len(pcm))
	copy(out[0:], "RIFF")
	binary.LittleEndian.PutUint32(out[4:], uint32(36+len(pcm)))
	copy(out[8:], "WAVE")
	copy(out[12:], "fmt ")
	binary.LittleEndian.PutUint32(out[16:], 16) // PCM fmt chunk size
	binary.LittleEndian.PutUint16(out[20:], 1)  // audio format: PCM
	binary.LittleEndian.PutUint16(out[22:], channels)
	binary.LittleEndian.PutUint32(out[24:], uint32(sampleRate))
	binary.LittleEndian.PutUint32(out[28:], uint32(sampleRate*blockAlign))
	binary.LittleEndian.PutUint16(out[32:], uint16(blockAlign))
	binary.LittleEndian.PutUint16(out[34:], bitsPerSample)
	copy(out[36:], "data")
	binary.LittleEndian.PutUint32(out[40:], uint32(len(pcm)))
	copy(out[headerSize:], pcm)
	return out
}
