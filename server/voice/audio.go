package main

/*
#cgo LDFLAGS: -l:libopus.so.0 -ldl
#include <stdlib.h>
#include <stdint.h>
#include <dlfcn.h>
void *opus_decoder_create(int, int, int *);
void opus_decoder_destroy(void *);
int opus_decode(void *, const unsigned char *, int, int16_t *, int, int);
void *opus_encoder_create(int, int, int, int *);
void opus_encoder_destroy(void *);
int opus_encode(void *, const int16_t *, int, unsigned char *, int);
static void *(*model_new)(const char *);
static void *(*recognizer_new)(void *, float);
static int (*accept_audio)(void *, const short *, int);
static const char *(*result)(void *);
static const char *(*final_result)(void *);
static void (*recognizer_free)(void *);
static int open_vosk(const char *path) {
    void *lib = dlopen(path, RTLD_NOW | RTLD_LOCAL);
    if (!lib) return 0;
    model_new = dlsym(lib, "vosk_model_new");
    recognizer_new = dlsym(lib, "vosk_recognizer_new");
    accept_audio = dlsym(lib, "vosk_recognizer_accept_waveform_s");
    result = dlsym(lib, "vosk_recognizer_result");
    final_result = dlsym(lib, "vosk_recognizer_final_result");
    recognizer_free = dlsym(lib, "vosk_recognizer_free");
    void (*set_loglevel)(int) = dlsym(lib, "vosk_set_log_level");
    if (set_loglevel) set_loglevel(-1);
    return model_new && recognizer_new && accept_audio && result && final_result && recognizer_free;
}
static void *load_model(const char *path) { return model_new(path); }
static void *new_recognizer(void *model) { return recognizer_new(model, 16000); }
static void free_recognizer(void *rec) { recognizer_free(rec); }
static int feed(void *rec, const int16_t *pcm, int size) { return accept_audio(rec, pcm, size); }
static const char *text_result(void *rec, int final) { return final ? final_result(rec) : result(rec); }
*/
import "C"

import (
	"encoding/json"
	"errors"
	"strings"
	"unsafe"
)

func loadVosk(library, path string) (unsafe.Pointer, error) {
	lib, dir := C.CString(library), C.CString(path)
	defer C.free(unsafe.Pointer(lib))
	defer C.free(unsafe.Pointer(dir))
	if C.open_vosk(lib) == 0 {
		return nil, errors.New("could not load libvosk")
	}
	model := C.load_model(dir)
	if model == nil {
		return nil, errors.New("could not load Russian Vosk model")
	}
	return model, nil
}

func recognition(rec unsafe.Pointer, final bool) string {
	var n C.int
	if final {
		n = 1
	}
	var part struct{ Text string }
	json.Unmarshal([]byte(C.GoString(C.text_result(rec, n))), &part)
	return part.Text
}

type decoder struct {
	opus, rec unsafe.Pointer
	pcm       [1920]int16
	parts     []string
	samples   []int16
	silero    bool
	capture
}

func newDecoder(model unsafe.Pointer) (*decoder, error) {
	var status C.int
	d := &decoder{opus: C.opus_decoder_create(16000, 1, &status)}
	if model != nil {
		d.rec = C.new_recognizer(model)
	}
	if d.opus == nil || model != nil && d.rec == nil {
		d.close()
		return nil, errors.New("audio decoder unavailable")
	}
	return d, nil
}

func (d *decoder) close() {
	if d.opus != nil {
		C.opus_decoder_destroy(d.opus)
	}
	if d.rec != nil {
		C.free_recognizer(d.rec)
	}
}

func (d *decoder) feed(packet []byte, auto bool) (bool, error) {
	if len(packet) == 0 || len(packet) > 1275 {
		return false, errors.New("invalid Opus packet size")
	}
	n := C.opus_decode(d.opus, (*C.uchar)(unsafe.Pointer(&packet[0])), C.int(len(packet)), (*C.int16_t)(unsafe.Pointer(&d.pcm[0])), C.int(len(d.pcm)), 0)
	if n <= 0 {
		return false, errors.New("invalid Opus packet")
	}
	if d.rec == nil {
		d.samples = append(d.samples, d.pcm[:n]...)
		if d.silero {
			active, err := speechFrame(d.pcm[:n], d.frames == 0)
			if err == nil {
				return d.detect(int(n), auto, active), nil
			}
			d.silero = false
			vadFallback()
		}
		return d.add(d.pcm[:n], auto), nil
	}
	switch C.feed(d.rec, (*C.int16_t)(unsafe.Pointer(&d.pcm[0])), n) {
	case -1:
		return false, errors.New("recognition failed")
	case 1:
		d.parts = append(d.parts, recognition(d.rec, false))
	}
	return d.add(d.pcm[:n], auto), nil
}

func (d *decoder) text() string {
	return strings.Join(strings.Fields(strings.Join(append(d.parts, recognition(d.rec, true)), " ")), " ")
}

func encodeAudio(pcm []int16, send func([]byte) error) error {
	var status C.int
	opus := C.opus_encoder_create(16000, 1, 2048, &status)
	if opus == nil {
		return errors.New("audio encoder unavailable")
	}
	defer C.opus_encoder_destroy(opus)
	var packet [1275]byte
	for len(pcm) > 0 {
		var frame [960]int16
		n := copy(frame[:], pcm)
		pcm = pcm[n:]
		size := C.opus_encode(opus, (*C.int16_t)(unsafe.Pointer(&frame[0])), 960, (*C.uchar)(unsafe.Pointer(&packet[0])), 1275)
		if size <= 0 {
			return errors.New("Opus encoding failed")
		}
		if err := send(packet[:size]); err != nil {
			return err
		}
	}
	return nil
}

type capture struct {
	frames, voiced, quiet int
	leadingQuiet          int
	previewVoiced         int
	fastRetryUsed         bool
	resumed               bool
}

func (c *capture) add(pcm []int16, auto bool) bool {
	var energy int64
	for _, v := range pcm {
		energy += int64(v) * int64(v)
	}
	return c.detect(len(pcm), auto, energy >= 250*250*int64(len(pcm)))
}

func (c *capture) detect(n int, auto, active bool) bool {
	c.frames += n
	if active {
		if c.voiced == 0 {
			c.leadingQuiet = c.frames - n
		}
		if c.voiced > 0 && c.quiet >= 180*16 {
			c.resumed = true
		}
		c.voiced += n
		c.quiet = 0
	} else {
		c.quiet += n
	}
	return c.frames >= 20*16000 || auto && (c.voiced >= 2880 && c.quiet >= 11000 || c.voiced < 2880 && c.quiet >= 6*16000)
}
