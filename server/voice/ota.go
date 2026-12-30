package main

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const otaPath = "/voice/firmware/"

type otaRelease struct {
	url                            string
	image                          []byte
	from, to, sourceELF, targetELF string
	deadline                       time.Time
	offered, closed                atomic.Bool
}

func otaVersion(v string) ([3]int, bool) {
	var n [3]int
	_, err := fmt.Sscanf(v, "%d.%d.%d", &n[0], &n[1], &n[2])
	return n, err == nil && n[0] >= 0 && n[1] >= 0 && n[2] >= 0 && v == fmt.Sprintf("%d.%d.%d", n[0], n[1], n[2])
}

func newer(from, to string) bool {
	a, ok := otaVersion(from)
	b, valid := otaVersion(to)
	if !ok || !valid {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// ESP32-S3 Secure Boot V2, RSA-3072. Pin the public key block of the
// known-good 2.6.6 release, never a key supplied by the release request.
func validOTASignature(image []byte) bool {
	const keyHash = "eaf9ccb51a9b4b12a776a011330557f25e221273a685be2e4371461e5f8bee87"
	if len(image) < 8192 || len(image)%4096 != 0 {
		return false
	}
	sig := image[len(image)-4096:]
	digest := sha256.Sum256(image[:len(image)-4096])
	if sig[0] != 0xe7 || sig[1] != 2 || crc32.ChecksumIEEE(sig[:1196]) != binary.LittleEndian.Uint32(sig[1196:]) ||
		!bytes.Equal(sig[4:36], digest[:]) || fmt.Sprintf("%x", sha256.Sum256(sig[36:812])) != keyHash {
		return false
	}
	modulus, signature := bytes.Clone(sig[36:420]), bytes.Clone(sig[812:1196])
	slices.Reverse(modulus)
	slices.Reverse(signature)
	key := rsa.PublicKey{N: new(big.Int).SetBytes(modulus), E: int(binary.LittleEndian.Uint32(sig[420:424]))}
	return rsa.VerifyPSS(&key, crypto.SHA256, digest[:], signature, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash}) == nil
}

func loadOTA(path, digest, endpoint string) (*otaRelease, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "wss" || u.Hostname() == "" || u.User != nil {
		return nil, errors.New("invalid OTA origin")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const slotSize = 0x3f0000
	image, err := io.ReadAll(io.LimitReader(f, slotSize+1))
	sum := sha256.Sum256(image)
	if err != nil || len(image) == 0 || len(image) > slotSize || hex.EncodeToString(sum[:]) != digest {
		return nil, errors.New("OTA image size or checksum mismatch")
	}
	from, source := os.Getenv("VOICE_OTA_FROM"), os.Getenv("VOICE_OTA_SOURCE_ELF")
	deadline, err := time.Parse(time.RFC3339, os.Getenv("VOICE_OTA_UNTIL"))
	decoded, decodeErr := hex.DecodeString(source)
	if err != nil || time.Until(deadline) <= 0 || time.Until(deadline) > 30*time.Minute || decodeErr != nil || len(decoded) != 32 {
		return nil, errors.New("invalid OTA source or release window")
	}
	if !validOTASignature(image) {
		return nil, errors.New("OTA signature rejected")
	}
	// ESP32-S3 application descriptor starts after the image and first segment headers.
	if image[0] != 0xe9 || binary.LittleEndian.Uint16(image[12:14]) != 9 ||
		binary.LittleEndian.Uint32(image[32:36]) != 0xabcd5432 ||
		!bytes.HasPrefix(image[80:112], []byte("xiaozhi\x00")) || !bytes.Contains(image, []byte("quandong-s3-dev\x00")) {
		return nil, errors.New("unexpected OTA image format or board")
	}
	to := string(bytes.TrimRight(image[48:80], "\x00"))
	if !newer(from, to) {
		return nil, errors.New("OTA target must be newer than source")
	}
	var key [24]byte
	if _, err := rand.Read(key[:]); err != nil {
		return nil, err
	}
	return &otaRelease{url: "https://" + u.Host + otaPath + hex.EncodeToString(key[:]), image: image, from: from, to: to, sourceELF: source, targetELF: hex.EncodeToString(image[176:208]), deadline: deadline}, nil
}

func (o *otaRelease) offer(w http.ResponseWriter, r *http.Request, reply map[string]any) {
	var request struct {
		Board       struct{ Name string }
		Application struct {
			Version string
			ELF     string `json:"elf_sha256"`
		}
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	if d.Decode(&request) != nil || d.Decode(new(any)) != io.EOF || request.Board.Name != "quandong-s3-dev" {
		return
	}
	app := request.Application
	if app.Version == o.to && app.ELF == o.targetELF {
		o.closed.Store(true)
		log.Printf("OTA: boot reported version=%s ELF matched sha256=%s", o.to, o.targetELF)
		return
	}
	if app.Version == o.from && app.ELF == o.sourceELF && time.Until(o.deadline) > 6*time.Minute && !o.closed.Load() && o.offered.CompareAndSwap(false, true) {
		log.Printf("OTA: offering %s -> %s", o.from, o.to)
		reply["firmware"] = map[string]string{"version": o.to, "url": o.url}
	}
}

func (o *otaRelease) download(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if o.closed.Load() || !time.Now().Before(o.deadline) || key == "" || !eq(o.url, "https://"+r.Host+otaPath+key) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	tag := fmt.Sprintf(`"%x"`, sha256.Sum256(o.image))
	w.Header().Set("ETag", tag)
	w.Header().Set("Accept-Ranges", "bytes")
	if match := r.Header.Get("If-Match"); match != "" && match != tag {
		w.WriteHeader(http.StatusPreconditionFailed)
		return
	}
	size, offset, status := len(o.image), 0, http.StatusOK
	if value := r.Header.Get("Range"); value != "" {
		// Only the single open-ended range used by the firmware is supported.
		start, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimPrefix(value, "bytes="), "-"), 10, 32)
		if err != nil || value != fmt.Sprintf("bytes=%d-", start) || start >= uint64(size) || len(r.Header.Values("Range")) != 1 {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", size))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		offset, status = int(start), http.StatusPartialContent
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, size-1, size))
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(size-offset))
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return
	}
	// Keep the proxy from getting a whole image ahead of the ESP32 flash writer.
	const page = 4096
	controller := http.NewResponseController(w)
	sent := offset
	defer func() { log.Printf("OTA: offset=%d wrote %d/%d bytes to proxy", offset, sent-offset, size-offset) }()
	for sent < len(o.image) {
		if sent > offset {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(otaDelay(len(o.image), sent)):
			}
		}
		chunk := o.image[sent:min(sent+page, len(o.image))]
		n, err := w.Write(chunk)
		sent += n
		if err != nil || n != len(chunk) || controller.Flush() != nil {
			return
		}
	}
}

func otaDelay(size, sent int) time.Duration {
	// The board requests Connection: close. Drain the backlog before the
	// final 64 KiB, then deliver individual pages below the flash write rate.
	const tail = 64 << 10
	if size > tail && size-sent <= tail {
		if size-sent+4096 > tail {
			return 10 * time.Second
		}
		return time.Second
	}
	return 160 * time.Millisecond
}
