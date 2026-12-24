FROM node:24-bookworm-slim AS ui
WORKDIR /src/frontend
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY docs/api/fixtures/ /src/docs/api/fixtures/
# Проверка типов охватывает тесты размещения поезда на маршрутах демокаталога.
COPY backend/internal/catalog/data/demo-v2.json /src/backend/internal/catalog/data/demo-v2.json
COPY frontend/ ./
# Vite копирует открытки в dist. Загрузчик каталога читает их через public.
ARG VITE_MODE=production
RUN npm run build -- --mode "$VITE_MODE" && mkdir /web && mv dist /web/dist && ln -s dist /web/public

FROM golang:1.25-bookworm AS server
WORKDIR /src/backend
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/cmd/ cmd/
COPY backend/internal/ internal/
RUN CGO_ENABLED=0 go build -trimpath -o /server ./cmd/server

FROM scratch
ARG VITE_MODE=production
ENV ADVENTURE_MODE=$VITE_MODE
WORKDIR /app/backend
COPY --from=server /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=server /server ./server
COPY --from=ui /web/ /app/frontend/
USER 65532:65532
ENTRYPOINT ["/app/backend/server"]
