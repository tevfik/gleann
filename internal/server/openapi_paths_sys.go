package server

// openAPIPathsSystem returns the system, proxy-control and index-mutation
// endpoints that are registered directly in routes() but had no OpenAPI
// entry, plus the public documentation endpoints (/api/docs and
// /api/openapi.json) so the contract covers them too.
func openAPIPathsSystem() map[string]any {
	nameParam := paramName()
	return map[string]any{
		"/api/logs": map[string]any{
			"get": map[string]any{
				"tags":        []string{"system"},
				"summary":     "Recent server log lines",
				"description": "Returns the last 100 lines captured in the in-memory log ring buffer, oldest first.",
				"operationId": "getLogs",
				"responses": map[string]any{
					"200": map[string]any{
						"description": "Recent log lines",
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{
									"type": "object",
									"properties": map[string]any{
										"logs": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
									},
								},
							},
						},
					},
					"403": map[string]any{"description": "The client is restricted by GLEANN_TAGS or a target"},
				},
			},
		},
		"/api/proxy/models": map[string]any{
			"get": map[string]any{
				"tags":        []string{"proxy"},
				"summary":     "List a provider's models (proxy)",
				"description": "Queries the provider (ollama, openai, ...) for its model list so the UI can fill the model dropdown. When `apikey` is omitted or the redacted placeholder, the stored key is used (only for the configured host). Admin scope. A request that a web page of another origin caused (Sec-Fetch-Site cross-site/same-site, foreign Origin or Referer) is refused with 403. Redirects are not followed, except on the host of the configured provider, and the provider's body and errors are not echoed.",
				"operationId": "proxyModels",
				"parameters": []map[string]any{
					{"name": "provider", "in": "query", "required": false, "schema": map[string]any{"type": "string", "example": "ollama"}, "description": "Provider to query: ollama or openai. Any other value answers 200 with an empty list."},
					{"name": "host", "in": "query", "required": false, "schema": map[string]any{"type": "string"}, "description": "Provider base URL; defaults to http://localhost:11434 for ollama and https://api.openai.com/v1 for openai"},
					{"name": "apikey", "in": "query", "required": false, "schema": map[string]any{"type": "string"}, "description": "Override the provider key; empty or redacted placeholder uses the stored key"},
				},
				"responses": map[string]any{
					"200": map[string]any{
						"description": "Provider models",
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{
									"type": "object",
									"properties": map[string]any{
										"models": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
									},
								},
							},
						},
					},
					"400": map[string]any{"description": "Invalid provider host"},
					"403": map[string]any{"description": "Cross-site request"},
					"500": map[string]any{"description": "The provider's answer could not be decoded"},
					"502": map[string]any{"description": "The provider could not be reached, is a restricted address, or answered with a status other than 200"},
					"504": map[string]any{"description": "The provider did not answer in time"},
				},
			},
		},
		"/stop": map[string]any{
			"post": map[string]any{
				"tags":        []string{"proxy", "system"},
				"summary":     "Stop a pass-through chat request",
				"description": "Only in proxy_mode passthrough (outside it: 404). With an id (`id` query parameter, or the X-Request-Id header): a request still searching in the proxy is cancelled and the answer is 200 {\"stopped\":\"<id>\"} (the chat request ends with 499); a request already sent upstream gets POST <upstream>/stop?id=<id> (a 404 is retried for about two seconds): an unreachable upstream answers 502, a 404 for an id the proxy still tracks answers 200 {\"stopped\":\"<id>\"}, any other answer is copied (status and body, application/json). Whatever the upstream answered, the proxy's own request for the id then ends too (the chat request ends with 499, or simply ends when its reply is already streaming). An id unknown to the proxy gets the upstream's answer, so 404 when it does not know it either. Without an id the call needs an admin token and is forwarded unchanged (raw query and body) to the upstream /stop. A client that closes its connection while its request runs upstream also gets the upstream stopped (best effort). Same token scope, target and tag checks as /v1/chat/completions. The upstream is the one the request was admitted for (X-Gleann-Upstream, see /v1/chat/completions); for an unknown id, or no id, the stop's own X-Gleann-Upstream header chooses it (400 malformed, 403 not allowed), else the configured server.",
				"operationId": "proxyStop",
				"parameters": []map[string]any{
					{"name": "id", "in": "query", "required": false, "description": "Request id (`[A-Za-z0-9._:-]`, 1 to 128 characters)", "schema": map[string]any{"type": "string"}},
					{"name": "X-Request-Id", "in": "header", "required": false, "description": "Request id, when `id` is not given", "schema": map[string]any{"type": "string"}},
					{"name": "X-Gleann-Upstream", "in": "header", "required": false, "description": "Base URL of an allowed LLM server (proxy_upstreams) for an unknown id or no id; ignored for an id in flight", "schema": map[string]any{"type": "string"}},
				},
				"responses": map[string]any{
					"200": map[string]any{"description": "{\"stopped\":\"<id>\"}, or the upstream response copied"},
					"400": map[string]any{"description": "Malformed request id or X-Gleann-Upstream"},
					"403": map[string]any{"description": "No request id and no admin token, X-Gleann-Upstream names a server that is not allowed, or the request's index is outside the client's target or the GLEANN_TAGS governance"},
					"404": map[string]any{"description": "Not in proxy_mode passthrough, or the id is unknown to the proxy and the upstream"},
					"502": map[string]any{"description": "Could not reach the upstream /stop"},
					"503": map[string]any{"description": "No upstream LLM server is configured"},
				},
			},
		},
		"/api/indexes/{name}/update": map[string]any{
			"post": map[string]any{
				"tags":        []string{"indexes"},
				"summary":     "Update (sync) an index with new or changed sources",
				"description": "Removes the passages of `sources` and adds `items`. When `items` is empty and `docs_root` is given, each source is read from disk and added again as one passage; without `docs_root` the sources are only removed. A never-built index answers 404. An index built with the configured `code_embedding_model` or `doc_embedding_model` is written with that model; any other model than the server's embedding_model answers 400.",
				"operationId": "updateIndex",
				"parameters":  []map[string]any{nameParam},
				"requestBody": map[string]any{
					"required": true,
					"content": map[string]any{
						"application/json": map[string]any{
							"schema": map[string]any{
								"type":        "object",
								"description": "At least one of `sources` or `items` is required",
								"properties": map[string]any{
									"sources": map[string]any{
										"type":        "array",
										"items":       map[string]any{"type": "string"},
										"description": "Sources whose passages are removed; with `docs_root` also the files to read, relative to it and inside it",
									},
									"docs_root": map[string]any{"type": "string", "description": "Base directory the `sources` paths are resolved against"},
									"items": map[string]any{
										"type":        "array",
										"description": "Passages to add directly, when the caller has the text in hand",
										"items": map[string]any{
											"type": "object",
											"properties": map[string]any{
												"text":     map[string]any{"type": "string"},
												"metadata": map[string]any{"type": "object", "additionalProperties": true},
											},
										},
									},
								},
							},
						},
					},
				},
				"responses": map[string]any{
					"200": map[string]any{
						"description": "Update result",
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{
									"type": "object",
									"properties": map[string]any{
										"status":          map[string]any{"type": "string", "example": "ok"},
										"index":           map[string]any{"type": "string"},
										"updated_sources": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
										"items_count":     map[string]any{"type": "integer"},
										"duration_ms":     map[string]any{"type": "integer", "format": "int64"},
										"mode":            map[string]any{"type": "string", "enum": []string{"in-place", "merge", "compact", "emptied", "noop"}, "description": "in-place (only the new texts embedded), merge (vector file rewritten from the stored vectors), compact (rebuilt from the remaining passages), emptied or noop"},
										"passages":        map[string]any{"type": "integer"},
										"removed":         map[string]any{"type": "integer"},
										"embedded_texts":  map[string]any{"type": "integer"},
										"graph_stale":     map[string]any{"type": "boolean", "description": "Present and true when the code graph may be stale"},
										"warning":         map[string]any{"type": "string", "description": "Warning shown with graph_stale"},
									},
								},
							},
						},
					},
					"400": map[string]any{"description": "Invalid name/body, no sources or items, a source path escaping docs_root, or a model mismatch"},
					"403": map[string]any{"description": "A source resolves outside the allowed roots, or access to the index is denied (checked again after waiting for the index lock)"},
					"404": map[string]any{"description": "Index not found; build it before updating"},
					"409": map[string]any{"description": "Another build or sync holds the index lock"},
					"500": map[string]any{"description": "Update failed"},
				},
			},
		},
		"/api/indexes/{name}/index-path": map[string]any{
			"post": map[string]any{
				"tags":        []string{"indexes"},
				"summary":     "Index a local directory (background task)",
				"description": "Starts a background indexing of a server-side directory into this index and returns immediately (the build runs as a background task, pollable via the task endpoints). The path must be inside the server's allowed roots.",
				"operationId": "indexPath",
				"parameters":  []map[string]any{nameParam},
				"requestBody": map[string]any{
					"required": true,
					"content": map[string]any{
						"application/json": map[string]any{
							"schema": map[string]any{
								"type":     "object",
								"required": []string{"path"},
								"properties": map[string]any{
									"path":        map[string]any{"type": "string", "description": "Server-side directory or file to index; must be inside the server's allowed roots"},
									"tags":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Tags stored with the index"},
									"description": map[string]any{"type": "string", "description": "Description stored with the index"},
									"mcp_exposed": map[string]any{"type": "boolean", "description": "Expose the index through the MCP endpoint"},
									"code_model":  map[string]any{"type": "string", "description": "Embedding model for code files"},
									"doc_model":   map[string]any{"type": "string", "description": "Embedding model for document files; with code_model also set, the build makes <name>-code and <name>-docs instead of <name>"},
									"auto_watch":  map[string]any{"type": "boolean", "description": "Watch the directory and keep every index the build made in sync with it"},
								},
							},
						},
					},
				},
				"responses": map[string]any{
					"200": map[string]any{
						"description": "Indexing started",
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{
									"type": "object",
									"properties": map[string]any{
										"status": map[string]any{"type": "string", "example": "indexing_started"},
										"path":   map[string]any{"type": "string"},
										"index":  map[string]any{"type": "string"},
									},
								},
							},
						},
					},
					"400": map[string]any{"description": "Invalid name/body, no path, or a reserved name for a new index (ending in .lock, .sync-bak, .sync.json, _graph.wal, _graph.shadow or _graph_file_hashes.db)"},
					"403": map[string]any{"description": "Path resolves outside the allowed roots, or access is denied to an index the build writes (with both code_model and doc_model: <name>-code and <name>-docs)"},
				},
			},
		},
		"/api/indexes/{name}/storage": map[string]any{
			"post": map[string]any{
				"tags":        []string{"indexes"},
				"summary":     "Switch the index storage mode",
				"description": "Switches an index between keeping vectors on disk (`store`) and re-embedding on demand (`recompute`). A conversion re-indexes from the stored passages and runs as a background task; an index that is already in the requested mode answers 200 with `unchanged`.",
				"operationId": "setStorage",
				"parameters":  []map[string]any{nameParam},
				"requestBody": map[string]any{
					"required": true,
					"content": map[string]any{
						"application/json": map[string]any{
							"schema": map[string]any{
								"type":       "object",
								"required":   []string{"mode"},
								"properties": map[string]any{"mode": map[string]any{"type": "string", "enum": []string{"store", "recompute"}}},
							},
						},
					},
				},
				"responses": map[string]any{
					"202": map[string]any{"description": "Conversion queued as a background task", "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"type": "object", "properties": map[string]any{"task_id": map[string]any{"type": "string"}, "mode": map[string]any{"type": "string"}}}}}},
					"200": map[string]any{"description": "Already in the requested mode; nothing to do", "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"type": "object", "properties": map[string]any{"mode": map[string]any{"type": "string"}, "unchanged": map[string]any{"type": "boolean", "example": true}}}}}},
					"400": map[string]any{"description": "Invalid mode or index name"},
					"404": map[string]any{"description": "Index not found"},
					"409": map[string]any{"description": "Index cannot be converted to the requested mode"},
					"501": map[string]any{"description": "This server was built without a storage converter"},
				},
			},
		},
		"/api/indexes/{name}/upload": map[string]any{
			"post": map[string]any{
				"tags":        []string{"indexes"},
				"summary":     "Upload a file into a new index",
				"description": "Receives a multipart/form-data file (field name `file`) and builds the index from it. An index that already has passages answers 409.",
				"operationId": "uploadIndex",
				"parameters":  []map[string]any{nameParam},
				"requestBody": map[string]any{
					"required": true,
					"content": map[string]any{
						"multipart/form-data": map[string]any{
							"schema": map[string]any{
								"type":     "object",
								"required": []string{"file"},
								"properties": map[string]any{
									"file": map[string]any{"type": "string", "format": "binary"},
									"tags": map[string]any{"type": "string", "description": "Tags stored with the index, comma separated or repeated. Under GLEANN_TAGS an allowed tag is required"},
								},
							},
						},
					},
				},
				"responses": map[string]any{
					"200": map[string]any{"description": "File indexed", "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"type": "object", "properties": map[string]any{"status": map[string]any{"type": "string", "example": "indexed"}, "file": map[string]any{"type": "string"}}}}}},
					"400": map[string]any{"description": "Invalid name, a reserved name for a new index (ending in .lock, .sync-bak, .sync.json, _graph.wal, _graph.shadow or _graph_file_hashes.db), no file, or bad filename"},
					"409": map[string]any{"description": "Index already has passages; upload targets empty indexes"},
					"413": map[string]any{"description": "The file is larger than GLEANN_MAX_UPLOAD_BYTES (default 2 GiB)"},
					"415": map[string]any{"description": "Not multipart/form-data, or a file type nothing can read"},
					"422": map[string]any{"description": "The file has no text to index, or the document reader plugin answered with an error (other than 503) for the file; error carries the plugin's message. No index is left behind"},
					"500": map[string]any{"description": "gleann's own failure: embedding or writing the index. The body is short (no build log, no paths) and carries an error id that is also in the server log"},
					"504": map[string]any{"description": "The request deadline passed (or the client left) before the build finished: the build is cancelled and no index is created, so the same upload can be sent again (never 409). If something could not be taken back, the body says a partly built index may remain"},
					"503": map[string]any{"description": "A build or sync holds the index lock, or the document reader plugin is not available: it did not start or become healthy within plugin_start_timeout (gleann waits, then starts it once more), a call timed out or could not connect, or the plugin answered 503 (its Retry-After is passed on). Retry-After header in seconds; default 5", "headers": map[string]any{"Retry-After": map[string]any{"schema": map[string]any{"type": "string"}}}},
				},
			},
		},
		"/api/indexes/{name}/watch": map[string]any{
			"post": map[string]any{
				"tags":        []string{"indexes"},
				"summary":     "Start or stop watching the index source",
				"description": "Turns the server's auto-indexer on or off for this index. With `enable` true the directory watched is `dir` when given, otherwise the directory recorded in the index metadata; a client-supplied `dir` must be inside the server's allowed roots. With `enable` false the index is unwatched.",
				"operationId": "watchIndex",
				"parameters":  []map[string]any{nameParam},
				"requestBody": map[string]any{
					"required": true,
					"content": map[string]any{
						"application/json": map[string]any{
							"schema": map[string]any{
								"type":     "object",
								"required": []string{"enable"},
								"properties": map[string]any{
									"enable": map[string]any{"type": "boolean", "description": "True starts watching, false stops it"},
									"dir":    map[string]any{"type": "string", "description": "Directory to watch; required when enabling if the index has no recorded source directory"},
								},
							},
						},
					},
				},
				"responses": map[string]any{
					"200": map[string]any{"description": "Watch updated", "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"type": "object", "properties": map[string]any{"status": map[string]any{"type": "string", "example": "ok"}, "watch": map[string]any{"type": "boolean"}}}}}},
					"400": map[string]any{"description": "Invalid name or body, missing `enable`, or no dir when enabling"},
					"403": map[string]any{"description": "Dir resolves outside the allowed roots, or access to the index is denied (checked again after waiting for the metadata lock)"},
					"404": map[string]any{"description": "Index not found"},
					"500": map[string]any{"description": "Read, watch, or auto-indexer error"},
					"503": map[string]any{"description": "The watch changed but the index metadata could not be updated; retry"},
				},
			},
		},

		// The interactive documentation endpoints are public, and the spec is
		// the same document a Postman import reads, so they are described here
		// too rather than left as gaps between the router and the contract.
		"/api/docs": map[string]any{
			"get": map[string]any{
				"tags":        []string{"system"},
				"summary":     "Swagger UI (public)",
				"description": "Single-page Swagger UI that loads /api/openapi.json. Public, like the specification itself.",
				"operationId": "swaggerUI",
				"security":    []map[string]any{},
				"responses": map[string]any{
					"200": map[string]any{
						"description": "HTML page",
						"content":     map[string]any{"text/html": map[string]any{"schema": map[string]any{"type": "string"}}},
					},
				},
			},
		},
		"/api/openapi.json": map[string]any{
			"get": map[string]any{
				"tags":        []string{"system"},
				"summary":     "OpenAPI 3.0 specification (public)",
				"description": "The machine-readable contract served to Swagger UI and to API clients such as Postman. Sent with `Cache-Control: public, max-age=3600`.",
				"operationId": "openAPISpec",
				"security":    []map[string]any{},
				"responses": map[string]any{
					"200": map[string]any{
						"description": "OpenAPI 3.0 document",
						"content":     map[string]any{"application/json": map[string]any{"schema": map[string]any{"type": "object"}}},
					},
				},
			},
		},
	}
}
