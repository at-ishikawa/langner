package inference

import (
	"context"
	"encoding/binary"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeSpeaker struct{}

func (fakeSpeaker) Speak(context.Context, SpeechRequest) (Speech, error) { return Speech{}, nil }

func TestStaticSpeakerResolver(t *testing.T) {
	got, err := StaticSpeakerResolver(fakeSpeaker{}).ResolveSpeaker(context.Background(), 1)
	require.NoError(t, err)
	assert.Equal(t, fakeSpeaker{}, got)

	_, err = StaticSpeakerResolver(nil).ResolveSpeaker(context.Background(), 1)
	assert.True(t, errors.Is(err, ErrNoCredential))
}

func TestPronunciationInstruction(t *testing.T) {
	tests := []struct {
		language string
		want     string
		notWant  string
	}{
		{language: "Latin", want: "restored classical Latin pronunciation"},
		{language: " latin ", want: "restored classical Latin pronunciation"},
		{language: "Greek", want: "reconstructed Ancient (Attic) Greek pronunciation"},
		{language: "Ancient Greek", want: "reconstructed Ancient (Attic) Greek pronunciation"},
		{language: "French", want: "as a native French speaker would", notWant: "Latin"},
		{language: "", want: "in its own language"},
	}
	for _, tt := range tests {
		t.Run(tt.language, func(t *testing.T) {
			got := PronunciationInstruction(tt.language)
			assert.Contains(t, got, tt.want)
			assert.Contains(t, got, "Say only the word itself")
			if tt.notWant != "" {
				assert.NotContains(t, got, tt.notWant)
			}
		})
	}
}

func TestWAVFromPCM16(t *testing.T) {
	pcm := []byte{1, 0, 2, 0, 3, 0}
	got := WAVFromPCM16(pcm, 24000)

	require.Len(t, got, 44+len(pcm))
	assert.Equal(t, "RIFF", string(got[0:4]))
	assert.Equal(t, uint32(36+len(pcm)), binary.LittleEndian.Uint32(got[4:]))
	assert.Equal(t, "WAVE", string(got[8:12]))
	assert.Equal(t, "fmt ", string(got[12:16]))
	assert.Equal(t, uint16(1), binary.LittleEndian.Uint16(got[20:]), "PCM format")
	assert.Equal(t, uint16(1), binary.LittleEndian.Uint16(got[22:]), "mono")
	assert.Equal(t, uint32(24000), binary.LittleEndian.Uint32(got[24:]), "sample rate")
	assert.Equal(t, uint32(48000), binary.LittleEndian.Uint32(got[28:]), "byte rate")
	assert.Equal(t, uint16(2), binary.LittleEndian.Uint16(got[32:]), "block align")
	assert.Equal(t, uint16(16), binary.LittleEndian.Uint16(got[34:]), "bits per sample")
	assert.Equal(t, "data", string(got[36:40]))
	assert.Equal(t, uint32(len(pcm)), binary.LittleEndian.Uint32(got[40:]))
	assert.Equal(t, pcm, got[44:])
}
