# syntax=docker/dockerfile:1
# Stage 1: bundle the frontend (CodeMirror, mermaid chunks, fonts).
FROM node:22-alpine AS web
WORKDIR /src
COPY package.json package-lock.json ./
RUN npm ci --ignore-scripts
COPY scripts ./scripts
COPY web ./web
COPY shared ./shared
RUN npm test && npm run build

# Stage 2: test and build the Go binary with the bundle embedded.
FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/web/dist ./web/dist
RUN go test ./... && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/shazydoc ./cmd/shazydoc

# Stage 3: minimal runtime, non-root, no shell.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/shazydoc /shazydoc
ENV PORT=8080
EXPOSE 8080
USER nonroot:nonroot
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 CMD ["/shazydoc", "healthcheck"]
ENTRYPOINT ["/shazydoc"]
