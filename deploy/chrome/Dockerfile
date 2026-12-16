# Plain Chromium for reading freewebnovel.com, driven by kobibri over DevTools.
# Kept out of the kobibri image, which it would take from 30 MB to 750.
FROM mirror.gcr.io/library/alpine:3.22

RUN apk add --no-cache chromium socat font-noto \
 && adduser -D -u 10002 chrome \
 && mkdir -p /profile && chown 10002:10002 /profile

COPY chrome.sh /usr/local/bin/chrome.sh

USER chrome
VOLUME /profile
EXPOSE 9222
ENTRYPOINT ["/bin/sh", "/usr/local/bin/chrome.sh"]
