# Remote access

Never port-forward plain HTTP to the internet. Your password would cross the
network in the clear. LCS says so on its status page when a device connects that
way. Pick one of these.

## Option 1: Tailscale

Install [Tailscale](https://tailscale.com) on the server and on your iPad or
iPhone, sign in to the same tailnet, and add the server's tailnet address
(`http://<tailscale-name>:8081`) in SpinRack. Nothing is exposed to the internet,
and the traffic is encrypted.

Nothing to type: open LCS's page at that same address, sign in, and press **Show the
code**. SpinRack scans it. Tailscale has to be on, on both, each time you read away
from home.

## Option 2: Reverse proxy with TLS

Put a proxy with a real certificate in front of LCS and expose only that.
With [Caddy](https://caddyserver.com) (it gets the certificate for you):

```
comics.example.com {
    reverse_proxy localhost:8081
}
```

Point a DNS record for `comics.example.com` at your server, open ports 80 and
443, and add `https://comics.example.com` in SpinRack. Keep `GUTTER_PASSWORD`
long and unique.

Another proxy must pass on the address you typed (`proxy_set_header Host
$http_host;` in nginx; Caddy does it by itself). LCS refuses changes from web
pages on other sites, and over plain `http` it tells its own pages by that
address, so without it the buttons in `/_admin/` can answer "cross-site request
refused". SpinRack isn't affected.
