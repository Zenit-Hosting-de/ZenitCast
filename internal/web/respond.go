package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/content"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/inbox"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/pipeline"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/sessions"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/source"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// Detail is one entry of error.details (validation problems).
type Detail struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// ErrorBody is the JSON error shape of every API error.
type ErrorBody struct {
	Error struct {
		Code    string   `json:"code"`
		Message string   `json:"message"`
		Details []Detail `json:"details,omitempty"`
	} `json:"error"`
}

// apiError is an error with a fixed HTTP answer.
type apiError struct {
	status  int
	code    string
	message string
	details []Detail
}

func (e *apiError) Error() string { return e.code + ": " + e.message }

func newError(status int, code, message string) *apiError {
	return &apiError{status: status, code: code, message: message}
}

func invalid(path, message string) *apiError {
	return &apiError{status: http.StatusUnprocessableEntity, code: "invalid", message: "Prüfe deine Eingaben.",
		details: []Detail{{Path: path, Message: message}}}
}

var (
	errNotFound    = newError(http.StatusNotFound, "not_found", "Nicht gefunden.")
	errUnavailable = newError(http.StatusServiceUnavailable, "unavailable", "Diese Funktion ist auf dieser Instanz nicht verfügbar.")
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if v == nil {
		return
	}
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code, message string, details []Detail) {
	var b ErrorBody
	b.Error.Code, b.Error.Message, b.Error.Details = code, message, details
	writeJSON(w, status, b)
}

func noContent(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// fail maps err to an API error response. Unknown errors are logged and
// answered with 500 without details.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	var ae *apiError
	var sve *settings.ValidationError
	var ie *pipeline.InputError
	var cve *content.ValidationError
	var dup *inbox.DuplicateError
	var fe *source.FetchError
	var pe *publish.Error
	var mbe *http.MaxBytesError
	switch {
	case errors.As(err, &ae):
		writeErr(w, ae.status, ae.code, ae.message, ae.details)
	case errors.As(err, &mbe):
		writeErr(w, http.StatusRequestEntityTooLarge, "too_large", "Die Anfrage ist zu groß.", nil)
	case errors.As(err, &cve):
		writeErr(w, http.StatusUnprocessableEntity, "invalid", "Prüfe deine Eingaben.", []Detail{{Path: cve.Path, Message: cve.Message}})
	case errors.Is(err, content.ErrInvalidInput):
		writeErr(w, http.StatusUnprocessableEntity, "invalid", "Prüfe deine Eingaben.", nil)
	case errors.As(err, &dup):
		var details []Detail
		if dup.ExistingID != uuid.Nil {
			details = []Detail{{Path: "existingId", Message: dup.ExistingID.String()}}
		}
		writeErr(w, http.StatusConflict, "duplicate_media", "Diese Datei befindet sich bereits in der Media-Inbox.", details)
	case errors.Is(err, inbox.ErrEmptyFile):
		writeErr(w, http.StatusUnprocessableEntity, "invalid", "Die hochgeladene Datei ist leer.", []Detail{{Path: "file", Message: "Die Datei darf nicht leer sein."}})
	case errors.Is(err, inbox.ErrFileTooLarge):
		writeErr(w, http.StatusRequestEntityTooLarge, "too_large", "Die Mediendatei überschreitet das Größenlimit.", nil)
	case errors.Is(err, inbox.ErrUnsupportedMedia):
		writeErr(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Nicht unterstütztes Dateiformat. Erlaubt sind MP4, WebM, PNG und JPG.", []Detail{{Path: "file", Message: "Nur MP4, WebM, PNG und JPG werden unterstützt."}})
	case errors.Is(err, inbox.ErrInvalidInput):
		writeErr(w, http.StatusUnprocessableEntity, "invalid", trimPrefix(err.Error()), nil)
	case errors.Is(err, inbox.ErrWatchDirUnconfigured):
		writeErr(w, http.StatusConflict, "watch_folder_disabled", "Es ist kein Watch-Folder konfiguriert (ZENITCAST_MEDIA_INBOX_DIR).", nil)
	case errors.As(err, &sve):
		details := make([]Detail, 0, len(sve.Fields))
		for _, f := range sve.Fields {
			details = append(details, Detail{Path: f.Path, Message: f.Message})
		}
		writeErr(w, http.StatusUnprocessableEntity, "invalid", "Die Konfiguration ist ungültig.", details)
	case errors.Is(err, settings.ErrUnknownKey):
		writeErr(w, http.StatusNotFound, "not_found", "Dieses Konfigurationsdokument gibt es nicht.", nil)
	case errors.Is(err, settings.ErrReadOnly):
		writeErr(w, http.StatusServiceUnavailable, "read_only", "Die Konfiguration ist hier nur lesbar.", nil)
	case errors.As(err, &ie):
		writeErr(w, http.StatusUnprocessableEntity, "invalid", "Prüfe deine Eingaben.", []Detail{{Path: ie.Path, Message: ie.Message}})
	case errors.Is(err, pipeline.ErrInvalidInput):
		writeErr(w, http.StatusUnprocessableEntity, "invalid", "Prüfe deine Eingaben.", nil)
	case errors.Is(err, source.ErrUnknownType):
		writeErr(w, http.StatusUnprocessableEntity, "invalid", "Diesen Quellentyp gibt es nicht.", []Detail{{Path: "type", Message: "Unbekannter Quellentyp."}})
	case errors.Is(err, source.ErrInvalidConfig):
		writeErr(w, http.StatusUnprocessableEntity, "invalid", "Die Einstellungen der Quelle sind ungültig.", []Detail{{Path: "config", Message: trimPrefix(err.Error())}})
	case errors.Is(err, source.ErrPollInProgress):
		writeErr(w, http.StatusConflict, "conflict", "Die Quelle wird gerade schon abgerufen.", nil)
	case errors.As(err, &fe):
		writeErr(w, http.StatusBadGateway, "fetch_failed", fe.Message, nil)
	case errors.Is(err, store.ErrVersionConflict):
		writeErr(w, http.StatusConflict, "version_conflict", "Der Datensatz wurde inzwischen geändert. Lade ihn neu.", nil)
	case errors.Is(err, review.ErrInvalidTransition):
		writeErr(w, http.StatusConflict, "invalid_transition", "Dieser Schritt ist im aktuellen Status nicht möglich.", nil)
	case errors.Is(err, review.ErrCommentRequired):
		writeErr(w, http.StatusUnprocessableEntity, "invalid", "Gib eine Begründung an.", []Detail{{Path: "comment", Message: "Gib eine Begründung an."}})
	case errors.Is(err, review.ErrNotApproved), errors.Is(err, schedule.ErrNotSchedulable):
		writeErr(w, http.StatusConflict, "not_approved", "Die aktuelle Version ist nicht freigegeben.", nil)
	case errors.Is(err, schedule.ErrPastTime):
		writeErr(w, http.StatusUnprocessableEntity, "invalid", "Der Zeitpunkt liegt in der Vergangenheit.", []Detail{{Path: "plannedAt", Message: "Der Zeitpunkt liegt in der Vergangenheit."}})
	case errors.Is(err, schedule.ErrRuleTooDense):
		msg := fmt.Sprintf("Die Regel ergibt zu viele Termine. Erlaubt sind höchstens %d Termine pro Tag, also höchstens einer pro Stunde.", schedule.MaxOccurrencesPerDay)
		writeErr(w, http.StatusUnprocessableEntity, "invalid", msg, []Detail{{Path: "rrule", Message: msg}})
	case errors.Is(err, schedule.ErrInvalidRule):
		writeErr(w, http.StatusUnprocessableEntity, "invalid", "Die Wiederholungsregel ist ungültig.", []Detail{{Path: "rrule", Message: "Die Wiederholungsregel ist ungültig."}})
	case errors.Is(err, schedule.ErrPlatformDisabled):
		writeErr(w, http.StatusConflict, "platform_disabled", "Die Plattform ist deaktiviert. Aktiviere sie, bevor du den Entwurf einplanst.", nil)
	case errors.Is(err, schedule.ErrNoSlot):
		writeErr(w, http.StatusConflict, "no_slot", "Es gibt keinen freien Zeitslot. Lege Zeitslots an oder wähle einen Zeitpunkt.", nil)
	case errors.Is(err, schedule.ErrEntryState):
		writeErr(w, http.StatusConflict, "invalid_transition", "Der Termin kann in seinem Status nicht geändert werden.", nil)
	case errors.Is(err, jobs.ErrNoAdapters):
		writeErr(w, http.StatusConflict, "no_adapters", "Für diese Aufgabe ist kein LLM-Adapter eingerichtet.", nil)
	case errors.Is(err, sessions.ErrWorkerUnavailable):
		writeErr(w, http.StatusServiceUnavailable, "worker_unavailable", "Der Worker läuft nicht. Starte ihn und versuche es erneut.", nil)
	case errors.Is(err, sessions.ErrUnknownSession):
		writeErr(w, http.StatusNotFound, "not_found", "Diese Sitzung gibt es nicht mehr.", nil)
	case errors.Is(err, sessions.ErrNotInteractive):
		writeErr(w, http.StatusConflict, "not_interactive", "Diese Sitzung nimmt keine Eingaben an.", nil)
	case errors.Is(err, sessions.ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		writeErr(w, http.StatusGatewayTimeout, "timeout", "Keine Antwort in der vorgesehenen Zeit.", nil)
	case errors.As(err, &pe):
		writeErr(w, http.StatusBadGateway, "platform_error", pe.Message, nil)
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "not_found", "Nicht gefunden.", nil)
	case errors.Is(err, store.ErrConflict):
		writeErr(w, http.StatusConflict, "conflict", "Der Vorgang steht im Konflikt mit dem aktuellen Zustand.", nil)
	case errors.Is(err, context.Canceled) && r.Context().Err() != nil:
		// Client went away; nothing useful to write.
	default:
		s.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		writeErr(w, http.StatusInternalServerError, "internal", "Interner Fehler.", nil)
	}
}

func trimPrefix(msg string) string {
	if i := strings.LastIndex(msg, ": "); i >= 0 && i+2 < len(msg) {
		return msg[i+2:]
	}
	return msg
}

// decode reads a JSON body (bounded) into v. An empty body leaves v as is.
// Unknown fields are rejected.
func (s *Server) decode(w http.ResponseWriter, r *http.Request, v any) error {
	body := http.MaxBytesReader(w, r.Body, s.opts.MaxBodyBytes)
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return err
		}
		return &apiError{status: http.StatusBadRequest, code: "bad_request", message: "Die Anfrage enthält kein gültiges JSON."}
	}
	if dec.More() {
		return &apiError{status: http.StatusBadRequest, code: "bad_request", message: "Die Anfrage enthält kein gültiges JSON."}
	}
	return nil
}

func pathID(r *http.Request, name string) (uuid.UUID, error) {
	id, err := uuid.Parse(r.PathValue(name))
	if err != nil {
		return uuid.Nil, errNotFound
	}
	return id, nil
}

func queryInt(r *http.Request, name string, def, max int) (int, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, invalid(name, "Gib eine ganze Zahl ab 0 an.")
	}
	if max > 0 && n > max {
		n = max
	}
	return n, nil
}

func queryTime(r *http.Request, name string) (*time.Time, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return nil, invalid(name, "Gib einen Zeitpunkt im Format RFC 3339 an.")
	}
	t = t.UTC()
	return &t, nil
}

func queryUUID(r *http.Request, name string) (*uuid.UUID, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return nil, nil
	}
	id, err := uuid.Parse(v)
	if err != nil {
		return nil, invalid(name, "Ungültige ID.")
	}
	return &id, nil
}

func itoa(i int) string { return strconv.Itoa(i) }
