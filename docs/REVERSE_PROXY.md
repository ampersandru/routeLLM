# Reverse Proxy Configuration (Streaming & Timeouts)

LLM prefill and streaming SSE responses can run for several minutes. Disable proxy buffering and raise read timeouts.

## Nginx / Nginx Proxy Manager

```nginx
location / {
    proxy_pass http://192.168.29.235:18030;
    proxy_http_version 1.1;
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;

    # Required for unbuffered streaming SSE
    proxy_buffering off;
    proxy_cache off;
    proxy_set_header Connection "";
    chunked_transfer_encoding on;

    # Match routeLLM total timeout (900s)
    proxy_read_timeout 900s;
    proxy_send_timeout 900s;
    proxy_connect_timeout 15s;
    client_max_body_size 32m;
}
```

## Caddy

```caddyfile
llm.example.com {
    reverse_proxy 192.168.29.235:18030 {
        flush_interval -1
        transport http {
            read_timeout 900s
            write_timeout 900s
        }
    }
}
```

When serving over HTTPS, set `security.cookie_secure: true` in routeLLM's configuration snapshot.
