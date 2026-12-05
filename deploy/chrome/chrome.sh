#!/bin/sh
# Chromium only listens for DevTools on 127.0.0.1, so socat opens it to the
# compose network. The sandbox needs user namespaces this container lacks.
socat TCP-LISTEN:9222,fork,reuseaddr TCP:127.0.0.1:9223 &
exec "$(command -v chromium-browser || command -v chromium)" \
  --headless --no-sandbox --disable-dev-shm-usage --disable-gpu \
  --remote-debugging-port=9223 --user-data-dir=/profile \
  --no-first-run --no-default-browser-check \
  --disable-background-timer-throttling --disable-renderer-backgrounding \
  --disable-backgrounding-occluded-windows about:blank
