/**
 * Copyright 2026 uk
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package memory

import (
	"fmt"
	"goto/pkg/server/middleware"
	"goto/pkg/util"
	"goto/pkg/util/payload"
	"io"
	"net/http"

	"github.com/gorilla/mux"
)

var (
	Middleware = middleware.NewMiddleware("memory", setRoutes, middlewareFunc)
)

// setRoutes registers the /memory API routes for configuring extraction and reading memory.
func setRoutes(r *mux.Router) {
	memoryRouter := middleware.RootPath("/memory")

	util.AddRoute(memoryRouter, "/contexts/add/{context}", addContext, "POST")
	util.AddRoute(memoryRouter, "/context/{context}/add/{key}={value}", addItem, "POST")
	util.AddRoute(memoryRouter, "/contexts/clear", clearMemory, "POST")

	util.AddRoute(memoryRouter, "/context/{ctxkey}/from/header/{header}", addContextMatch, "POST")
	util.AddRouteQ(memoryRouter, "/context/{ctxkey}/from/uri", addContextMatch, "uri", "POST")

	util.AddRoute(memoryRouter, "/context/{ctxkey}/memory/from/header/{header}", addHeaderQueryMatch, "POST")
	util.AddRoute(memoryRouter, "/context/{ctxkey}/memory/from/query/{query}", addHeaderQueryMatch, "POST")
	util.AddRoute(memoryRouter, "/context/{ctxkey}/memory/from/body/regex/{key}={regex}", addBodyRegexMatch, "POST")
	util.AddRoute(memoryRouter, "/context/{ctxkey}/memory/from/body/paths/{paths}", addBodyJSONPathMatch, "POST")
	util.AddRoute(memoryRouter, "/context/{ctxkey}/memory/from/body/transform", setPayloadTransform, "POST")

	// util.AddRoute(memoryRouter, "/context/{ctxkey}/memory/apply/on/header/{header}/add/{header2}/{key}", applyHeaderFromMemory, "POST")
	// util.AddRoute(memoryRouter, "/context/{ctxkey}/memory/apply/on/header/{header}/replace/{header2}/{key}", applyHeaderFromMemory, "POST")
	// util.AddRoute(memoryRouter, "/context/{ctxkey}/memory/apply/on/header/{header}/set/value/{key}", applyHeaderFromMemory, "POST")

	// util.AddRoute(memoryRouter, "/context/{ctxkey}/memory/apply/on/query/{query}/add/{query2}/{key}", applyQueryFromMemory, "POST")
	// util.AddRoute(memoryRouter, "/context/{ctxkey}/memory/apply/on/query/{query}/replace/{query2}/{key}", applyQueryFromMemory, "POST")
	// util.AddRoute(memoryRouter, "/context/{ctxkey}/memory/apply/on/query/{query}/set/value/{key}", applyQueryFromMemory, "POST")

	// util.AddRoute(memoryRouter, "/context/{ctxkey}/memory/apply/on/body/regex/{regex}/add/{regex2}/{key}", applyBodyRegexFromMemory, "POST")
	// util.AddRoute(memoryRouter, "/context/{ctxkey}/memory/apply/on/body/regex/{regex}/replace/{regex2}/{key}", applyBodyRegexFromMemory, "POST")
	// util.AddRoute(memoryRouter, "/context/{ctxkey}/memory/apply/on/body/regex/{regex}/set/{key}", applyBodyRegexFromMemory, "POST")

	// util.AddRoute(memoryRouter, "/context/{ctxkey}/memory/apply/on/body/path/{path}/add/{path2}/{key}", applyBodyPathFromMemory, "POST")
	// util.AddRoute(memoryRouter, "/context/{ctxkey}/memory/apply/on/body/path/{path}/replace/{path2}/{key}", applyBodyPathFromMemory, "POST")
	// util.AddRoute(memoryRouter, "/context/{ctxkey}/memory/apply/on/body/path/{path}/set/value/{key}", applyBodyPathFromMemory, "POST")

	util.AddRoute(memoryRouter, "/contexts/memory", getMemory, "GET")
	util.AddRoute(memoryRouter, "/context/{context}/memory", getMemory, "GET")
	util.AddRoute(memoryRouter, "/context/{context}/memory/get/{key}", getMemory, "GET")
	util.AddRoute(memoryRouter, "/context/{ctxkey}", getMemoryExtractors, "GET")
	util.AddRoute(memoryRouter, "/contexts", getMemoryExtractors, "GET")

}

// addContext creates a memory context on the request's port.
func addContext(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	ctx := util.GetStringParamValue(r, "context")
	msg := ""
	if ctx != "" {
		GetMemoryManager(port).AddContext(ctx)
		msg = fmt.Sprintf("Added Context [%s] to memory of port [%d]", ctx, port)
	} else {
		w.WriteHeader(http.StatusBadRequest)
		msg = "Missing context"
	}
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// clearMemory removes all the contexts of the request's port, and what they have stored.
func clearMemory(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	GetMemoryManager(port).Clear()
	msg := fmt.Sprintf("Cleared memory of port [%d]", port)
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// addItem stores a key and value (from the path or the body) into a memory context.
func addItem(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	ctx := util.GetStringParamValue(r, "context")
	key := util.GetStringParamValue(r, "key")
	value := util.GetStringParamValue(r, "value")
	if value == "" {
		if b, err := io.ReadAll(r.Body); err == nil {
			value = string(b)
		}
	}
	msg := ""
	if ctx != "" && key != "" && value != "" {
		GetMemoryManager(port).GetOrAddContext(ctx).Add(key, value)
		msg = fmt.Sprintf("Stored [%s: %s] into Context [%s] in memory of port [%d]", key, value, ctx, port)
	} else {
		w.WriteHeader(http.StatusBadRequest)
		msg = "Missing context/key/value"
	}
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// addContextMatch sets the header (or URI) that identifies the context for a context key.
func addContextMatch(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	ctxkey := util.GetStringParamValue(r, "ctxkey")
	header := util.GetStringParamValue(r, "header")
	msg := ""
	if header != "" {
		GetMemoryManager(port).AddContextMatch(ctxkey, header)
		msg = fmt.Sprintf("Added Context Key [%s] Match on header [%s] for memory context on port [%d]", ctxkey, header, port)
	} else {
		w.WriteHeader(http.StatusBadRequest)
		msg = "Missing header key"
	}
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// addHeaderQueryMatch configures a header or query param to extract into memory for a context key.
func addHeaderQueryMatch(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	ctxkey := util.GetStringParamValue(r, "ctxkey")
	header := util.GetStringParamValue(r, "header")
	query := util.GetStringParamValue(r, "query")
	m := GetMemoryManager(port)
	msg := ""
	if header != "" {
		m.AddHeaderMatch(ctxkey, header)
		msg = fmt.Sprintf("Added Context Key [%s] Memory Extraction from Header [%s] for memory of port [%d]", ctxkey, header, port)
	} else if query != "" {
		m.AddQueryMatch(ctxkey, query)
		msg = fmt.Sprintf("Added Context Key [%s] Memory Extraction from Query [%s] for memory of port [%d]", ctxkey, query, port)
	} else {
		w.WriteHeader(http.StatusBadRequest)
		msg = "Missing header/query key"
	}
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// addBodyRegexMatch configures a regex whose body matches are extracted into memory under a key for a context key.
func addBodyRegexMatch(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	ctxkey := util.GetStringParamValue(r, "ctxkey")
	key := util.GetStringParamValue(r, "key")
	regex := util.GetStringParamValue(r, "regex")
	m := GetMemoryManager(port)
	msg := ""
	if key != "" && regex != "" {
		if err := m.AddBodyRegexMatch(ctxkey, key, regex); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			msg = fmt.Sprintf("Failed to add Body Regex match [%s: %s] with error: %s", key, regex, err.Error())
		} else {
			msg = fmt.Sprintf("Added Context Key [%s] Memory Extraction from Body Regex match [%s: %s] for memory of port [%d]", ctxkey, key, regex, port)
		}
	} else {
		w.WriteHeader(http.StatusBadRequest)
		msg = "Missing key or regex"
	}
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// addBodyJSONPathMatch configures JSON paths to extract from the body into memory for a context key.
func addBodyJSONPathMatch(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	ctxkey := util.GetStringParamValue(r, "ctxkey")
	paths := util.GetStringParamValue(r, "paths")
	m := GetMemoryManager(port)
	msg := ""
	if paths != "" {
		m.AddBodyJsonPathMatch(ctxkey, paths)
		msg = fmt.Sprintf("Added Context Key [%s] Memory Extraction from Body Json Path match [%s] for memory of port [%d]", ctxkey, paths, port)
	} else {
		w.WriteHeader(http.StatusBadRequest)
		msg = "Missing body match criteria"
	}
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// setPayloadTransform sets the body transforms, from the request's JSON payload, applied before extraction for a context key.
func setPayloadTransform(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	msg := ""
	var transforms []*util.Transform
	if err := payload.ReadJsonPayload(r, &transforms); err == nil {
		m := GetMemoryManager(port)
		ctxkey := util.GetStringParamValue(r, "ctxkey")
		if err := m.SetBodyTransformation(ctxkey, transforms); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			msg = fmt.Sprintf("Invalid payload: %s", err.Error())
		} else {
			msg = fmt.Sprintf("Added Context Key [%s] Pre-Extraction Body Transform match [%s] for memory of port [%d]", ctxkey, util.ToJSONText(transforms), port)
		}
	} else {
		w.WriteHeader(http.StatusBadRequest)
		msg = "Invalid payload"
	}
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// func applyHeaderFromMemory(w http.ResponseWriter, r *http.Request) {
// 	port := util.GetRequestOrListenerPortNum(r)
// 	ctxkey := util.GetStringParamValue(r, "ctxkey")
// 	header := util.GetStringParamValue(r, "header")
// 	header2 := util.GetStringParamValue(r, "header2")
// 	key := util.GetStringParamValue(r, "key")
// 	msg := ""
// 	defer func() {
// 		fmt.Fprintln(w, msg)
// 		util.AddLogMessage(msg, r)
// 	}()
// 	if header == "" || key == "" {
// 		msg = "Missing required values: header/key"
// 		return
// 	}
// 	m := GetMemoryManager(port)
// 	if header != "" {
// 		m.AddHeaderMatch(ctxkey, header)
// 		msg = fmt.Sprintf("Added Context Key [%s] Memory Extraction from Header [%s] for memory of port [%d]", ctxkey, header, port)
// 	} else if query != "" {
// 		m.AddQueryMatch(ctxkey, query)
// 		msg = fmt.Sprintf("Added Context Key [%s] Memory Extraction from Query [%s] for memory of port [%d]", ctxkey, query, port)
// 	} else {
// 		w.WriteHeader(http.StatusBadRequest)
// 		msg = "Missing header/query key"
// 	}
// }

// getMemoryExtractors reports the extractor of a context key, or all extractors, as JSON.
func getMemoryExtractors(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	ctxKey := util.GetStringParamValue(r, "ctxkey")
	data := GetMemoryManager(port).GetContextExtractors(ctxKey)
	payload.WriteJsonPayload(w, data)
	util.AddLogMessage("Reported Context Extractors", r)
}

// getMemory reports a context's memory, a single key's value, or all contexts' memory.
func getMemory(w http.ResponseWriter, r *http.Request) {
	port := util.GetRequestOrListenerPortNum(r)
	ctx := util.GetStringParamValue(r, "context")
	key := util.GetStringParamValue(r, "key")
	if ctx == "-" {
		ctx = ""
	}
	mm := GetMemoryManager(port)
	memory := mm.GetOrAddContext(ctx)
	if key != "" {
		fmt.Fprintln(w, memory.Get(key))
	} else if ctx != "" {
		payload.WriteJsonPayload(w, memory)
	} else {
		payload.WriteJsonPayload(w, mm.GetContexts())
	}
	util.AddLogMessage(fmt.Sprintf("Reported Memory for Context [%s] Key [%s]", ctx, key), r)
}
