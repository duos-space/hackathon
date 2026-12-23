FROM ghcr.io/pressly/goose:v3.30.2
COPY *.sql /migrations/
CMD ["up"]
