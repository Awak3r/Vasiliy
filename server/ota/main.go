package main

import (
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type release struct {
	origin, deviceID, from, version string
	image                           []byte
}

func routes(board string, candidate *release) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	})
	mux.HandleFunc("POST /xiaozhi/ota/{$}", func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Board       struct{ Name string }
			Application struct{ Version string }
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
		if err := dec.Decode(&request); err != nil || dec.Decode(new(any)) != io.EOF || request.Application.Version == "" {
			http.Error(w, "invalid OTA request", http.StatusBadRequest)
			return
		}
		if request.Board.Name != board {
			http.Error(w, "unsupported board", http.StatusForbidden)
			return
		}
		// Returning the running version with no URL leaves the firmware unchanged.
		version, download := request.Application.Version, ""
		if candidate != nil && version == candidate.from && strings.EqualFold(r.Header.Get("Device-Id"), candidate.deviceID) {
			version, download = candidate.version, candidate.origin+"/firmware.bin"
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]map[string]string{
			"firmware": {"version": version, "url": download},
		})
	})
	if candidate != nil {
		mux.HandleFunc("GET /firmware.bin", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Length", fmt.Sprint(len(candidate.image)))
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(candidate.image)
		})
	}
	return mux
}

func main() {
	listen := flag.String("listen", "127.0.0.1:18443", "private address behind Caddy")
	board := flag.String("board", "quandong-s3-dev", "supported XiaoZhi board name")
	image := flag.String("image", "", "optional signed test image")
	digest := flag.String("sha256", "", "expected SHA-256 of the test image")
	origin := flag.String("origin", "", "external HTTPS origin")
	device := flag.String("device-id", "", "target board's Device-Id")
	from := flag.String("from", "", "exact running version eligible for the test")
	version := flag.String("version", "", "test image version")
	flag.Parse()
	var candidate *release
	if *image != "" {
		u, err := url.Parse(*origin)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || *device == "" || *from == "" || *version == "" || *from == *version {
			log.Fatal("test image requires an HTTPS origin, device ID and distinct source and target versions")
		}
		f, err := os.Open(*image)
		if err != nil {
			log.Fatal(err)
		}
		const slotSize = 0x3f0000
		data, err := io.ReadAll(io.LimitReader(f, slotSize+1))
		_ = f.Close()
		if err != nil || len(data) == 0 || len(data) > slotSize || !strings.EqualFold(*digest, fmt.Sprintf("%x", sha256.Sum256(data))) {
			log.Fatal("test image unreadable, invalid size or SHA-256 mismatch")
		}
		candidate = &release{origin: *origin, deviceID: *device, from: *from, version: *version, image: data}
	} else if *digest != "" || *origin != "" || *device != "" || *from != "" || *version != "" {
		log.Fatal("release flags require an image")
	}
	server := &http.Server{
		Addr: *listen, Handler: routes(*board, candidate), ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout: 5 * time.Second, WriteTimeout: 90 * time.Second, IdleTimeout: 30 * time.Second,
	}
	log.Fatal(server.ListenAndServe())
}
