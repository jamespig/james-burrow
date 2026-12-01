package articles

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
)

type Handler struct{ Service *Service }

func send(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func fail(w http.ResponseWriter, err error) {
	status, code, msg := 503, "SERVICE_UNAVAILABLE", "Please try again later."
	switch {
	case errors.Is(err, ErrUnauthorized):
		status, code, msg = 401, "UNAUTHORIZED", "Authentication required."
	case errors.Is(err, ErrForbidden):
		status, code, msg = 403, "FORBIDDEN", "Access denied."
	case errors.Is(err, ErrInvalid):
		status, code, msg = 400, "INVALID_INPUT", "Invalid article fields."
	case errors.Is(err, ErrNotFound):
		status, code, msg = 404, "NOT_FOUND", "Article not found."
	case errors.Is(err, ErrConflict):
		status, code, msg = 409, "CONFLICT", "Article state or slug conflicts."
	}
	var fields *ValidationError
	if errors.As(err, &fields) {
		status, code, msg = 400, "INVALID_INPUT", "Article fields are invalid."
	}
	var id [12]byte
	_, _ = rand.Read(id[:])
	data := map[string]any{"code": code, "message": msg, "request_id": hex.EncodeToString(id[:])}
	if fields != nil {
		data["fields"] = fields.Fields
	}
	send(w, status, map[string]any{"error": data})
}
func read(w http.ResponseWriter, r *http.Request, dest any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1100000)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(dest) != nil || dec.Decode(&struct{}{}) != io.EOF {
		fail(w, ErrInvalid)
		return false
	}
	return true
}
func (h Handler) Create(w http.ResponseWriter, r *http.Request) {
	var d Draft
	if !read(w, r, &d) {
		return
	}
	id, e := h.Service.Create(r.Context(), d)
	if e != nil {
		fail(w, e)
		return
	}
	send(w, 201, map[string]any{"id": id, "revision": 1})
}
func (h Handler) List(w http.ResponseWriter, r *http.Request) {
	limit, offset, e := pagination(r)
	if e != nil {
		fail(w, e)
		return
	}
	a, e := h.Service.List(r.Context(), limit, offset)
	if e != nil {
		fail(w, e)
		return
	}
	send(w, 200, map[string]any{"articles": a, "limit": limit, "offset": offset})
}
func (h Handler) Get(w http.ResponseWriter, r *http.Request) {
	a, e := h.Service.Get(r.Context(), r.PathValue("id"))
	if e != nil {
		fail(w, e)
		return
	}
	send(w, 200, a)
}
func (h Handler) Save(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Revision *int64 `json:"revision"`
		Draft    *Draft `json:"draft"`
	}
	if !read(w, r, &in) {
		return
	}
	if in.Revision == nil || in.Draft == nil {
		fail(w, ErrInvalid)
		return
	}
	if e := h.Service.Save(r.Context(), r.PathValue("id"), *in.Revision, *in.Draft); e != nil {
		fail(w, e)
		return
	}
	send(w, 200, map[string]any{"id": r.PathValue("id"), "revision": *in.Revision + 1})
}
func (h Handler) Publish(w http.ResponseWriter, r *http.Request)   { h.state(w, r, true) }
func (h Handler) Unpublish(w http.ResponseWriter, r *http.Request) { h.state(w, r, false) }
func (h Handler) state(w http.ResponseWriter, r *http.Request, publish bool) {
	var in struct {
		Revision *int64 `json:"revision"`
	}
	if !read(w, r, &in) {
		return
	}
	if in.Revision == nil {
		fail(w, ErrInvalid)
		return
	}
	var e error
	if publish {
		e = h.Service.Publish(r.Context(), r.PathValue("id"), *in.Revision)
	} else {
		e = h.Service.Unpublish(r.Context(), r.PathValue("id"), *in.Revision)
	}
	if e != nil {
		fail(w, e)
		return
	}
	send(w, 200, map[string]any{"id": r.PathValue("id"), "revision": *in.Revision + 1})
}
func (h Handler) PublicGet(w http.ResponseWriter, r *http.Request) {
	a, e := h.Service.PublicBySlug(r.Context(), r.PathValue("slug"))
	if e != nil {
		fail(w, e)
		return
	}
	send(w, 200, a)
}
func pagination(r *http.Request) (int, int, error) {
	limit, offset := 20, 0
	var e error
	if v := r.URL.Query().Get("limit"); v != "" {
		limit, e = strconv.Atoi(v)
		if e != nil {
			return 0, 0, ErrInvalid
		}
	}
	if v := r.URL.Query().Get("offset"); v != "" {
		offset, e = strconv.Atoi(v)
		if e != nil {
			return 0, 0, ErrInvalid
		}
	}
	return limit, offset, nil
}
func (h Handler) PublicList(w http.ResponseWriter, r *http.Request) {
	limit, offset, e := pagination(r)
	if e != nil {
		fail(w, e)
		return
	}
	a, e := h.Service.PublicList(r.Context(), limit, offset)
	if e != nil {
		fail(w, e)
		return
	}
	send(w, 200, map[string]any{"articles": a, "limit": limit, "offset": offset})
}
