package server

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/JunDavd/gentle-mobile-hub/internal/domain"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const multipartOverheadBytes = 1 << 20 // 1 MiB allowance for multipart headers and boundaries

// Options configures the HTTP server handler and its dependencies.
type Options struct {
	Version          string
	Token            string
	MaxArtifactBytes int64
	Devices          domain.DeviceManager
	UI               domain.UIDriver
	Artifacts        domain.ArtifactStore
	StreamableOpts   *mcp.StreamableHTTPOptions
}

type maxBytesProvider interface {
	MaxBytes() int64
}

// NewHandler builds the HTTP mux serving /healthz, /mcp, and /v1/artifacts.
func NewHandler(opts Options) http.Handler {
	version := strings.TrimSpace(opts.Version)
	if version == "" {
		version = "dev"
	}

	maxArtifactBytes := opts.MaxArtifactBytes
	if maxArtifactBytes <= 0 {
		if provider, ok := opts.Artifacts.(maxBytesProvider); ok {
			maxArtifactBytes = provider.MaxBytes()
		}
	}

	mcpServer := NewMCPServer(version, opts.Devices, opts.UI, opts.Artifacts)

	streamOpts := &mcp.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
	}
	if opts.StreamableOpts != nil {
		copied := *opts.StreamableOpts
		streamOpts = &copied
	}
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return mcpServer
	}, streamOpts)

	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"status":  "ok",
			"version": version,
		})
	})

	mux.Handle("/mcp", BearerAuth(opts.Token, mcpHandler))

	mux.Handle("POST /v1/artifacts", BearerAuth(opts.Token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handleUploadArtifact(w, r, opts.Artifacts, maxArtifactBytes)
	})))

	mux.Handle("DELETE /v1/artifacts/{id}", BearerAuth(opts.Token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handleDeleteArtifact(w, r, opts.Artifacts)
	})))

	return mux
}

func handleUploadArtifact(w http.ResponseWriter, r *http.Request, store domain.ArtifactStore, maxArtifactBytes int64) {
	if store == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "artifact store unavailable")
		return
	}

	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	var (
		art domain.Artifact
		err error
	)

	if strings.EqualFold(mediaType, "multipart/form-data") {
		if maxArtifactBytes > 0 {
			r.Body = http.MaxBytesReader(w, r.Body, maxArtifactBytes+multipartOverheadBytes)
		}
		art, err = saveMultipartArtifact(r, store)
	} else {
		filename := strings.TrimSpace(r.Header.Get("X-Filename"))
		if filename == "" {
			writeJSONError(w, http.StatusBadRequest, "missing X-Filename header")
			return
		}
		if maxArtifactBytes > 0 {
			r.Body = http.MaxBytesReader(w, r.Body, maxArtifactBytes+1)
		}
		art, err = store.Save(filename, r.Body)
	}

	if err != nil {
		writeArtifactError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, art)
}

func saveMultipartArtifact(r *http.Request, store domain.ArtifactStore) (domain.Artifact, error) {
	mr, err := r.MultipartReader()
	if err != nil {
		return domain.Artifact{}, errors.Join(domain.ErrInvalidInput, errors.New("invalid multipart form data"))
	}

	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return domain.Artifact{}, errors.Join(domain.ErrInvalidInput, errors.New("missing multipart field \"file\""))
		}
		if err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				return domain.Artifact{}, err
			}
			return domain.Artifact{}, errors.Join(domain.ErrInvalidInput, errors.New("malformed multipart body"))
		}

		if part.FormName() != "file" {
			_ = part.Close()
			continue
		}

		filename := part.FileName()
		art, saveErr := store.Save(filename, part)
		_ = part.Close()
		return art, saveErr
	}
}

func handleDeleteArtifact(w http.ResponseWriter, r *http.Request, store domain.ArtifactStore) {
	if store == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "artifact store unavailable")
		return
	}

	id := r.PathValue("id")
	if err := store.Delete(id); err != nil {
		switch {
		case errors.Is(err, domain.ErrInvalidInput):
			writeJSONError(w, http.StatusBadRequest, "invalid artifact id")
		case errors.Is(err, domain.ErrNotFound):
			writeJSONError(w, http.StatusNotFound, "artifact not found")
		default:
			writeJSONError(w, http.StatusInternalServerError, "failed to delete artifact")
		}
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func writeArtifactError(w http.ResponseWriter, err error) {
	var maxBytesErr *http.MaxBytesError
	switch {
	case errors.As(err, &maxBytesErr), errors.Is(err, domain.ErrArtifactTooLarge):
		writeJSONError(w, http.StatusRequestEntityTooLarge, "artifact exceeds maximum allowed size")
	case errors.Is(err, domain.ErrUnsupportedArtifact):
		writeJSONError(w, http.StatusUnsupportedMediaType, "unsupported artifact file extension (allowed: .apk, .ipa, .zip)")
	case errors.Is(err, domain.ErrInvalidInput):
		writeJSONError(w, http.StatusBadRequest, sanitizeErrorText(err.Error()))
	default:
		writeJSONError(w, http.StatusInternalServerError, "failed to store artifact")
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
