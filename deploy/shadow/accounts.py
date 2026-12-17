"""hosting-service's accounts as the mobile panel reads them (GET /api/v1/hosting/accounts[/id]).

The shadow run's platform step writes the accounts it provisioned to /run/shadow/accounts.json
({user_id: [account, ...]}); each caller sees only its own, as in the real service. The token
is checked by the mobile panel itself; here only its subject is read.
"""
import base64, json, http.server
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        try:
            token = self.headers.get("Authorization", "").removeprefix("Bearer ")
            part = token.split(".")[1]
            sub = json.loads(base64.urlsafe_b64decode(part + "=" * (-len(part) % 4)))["sub"]
            items = json.load(open("/run/shadow/accounts.json")).get(sub, [])
        except (OSError, ValueError, KeyError, IndexError):
            self.send_response(401); self.end_headers(); return
        path = self.path.split("?")[0]
        if path == "/api/v1/hosting/accounts":
            body = json.dumps({"items": items}).encode()
        else:
            one = [a for a in items if path == "/api/v1/hosting/accounts/" + a["id"]]
            if not one:
                self.send_response(404); self.end_headers(); return
            body = json.dumps(one[0]).encode()
        self.send_response(200); self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body))); self.end_headers(); self.wfile.write(body)
    def log_message(self, *a): pass
http.server.ThreadingHTTPServer(("127.0.0.1", 8000), H).serve_forever()
