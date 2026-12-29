FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/vexel ./cmd/server \
 && mkdir -p /out/data /out/media

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/vexel /vexel
# Owned by the runtime user, so new named volumes are writable.
COPY --from=build --chown=nonroot:nonroot /out/data /data
COPY --from=build --chown=nonroot:nonroot /out/media /media
ENV TVCTRL_DATA_FILE=/data/state.json \
    TVCTRL_MEDIA_DIR=/media \
    TVCTRL_IPK_PATH=/data/player.ipk
VOLUME ["/data", "/media"]
EXPOSE 8080 8443
ENTRYPOINT ["/vexel"]
