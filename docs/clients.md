# Call the private service

The deployed service is private ([ADR 0003](adr/0003-authentication-delegated-to-cloud-run.md)). Cloud Run
checks every request before the application sees it: a caller needs an identity token, for a program with the
service URL as its audience, and the identity behind the token needs the `roles/run.invoker` role on the service. The
examples use the placeholders `https://SERVICE_URL` and `PROJECT_ID`.

## Shell, on a workstation

With your own account, if it has `roles/run.invoker`. Cloud Run accepts this token, but `gcloud` cannot set its
audience, so keep this form for tests by hand:

```sh
curl -fsS -H "Authorization: Bearer $(gcloud auth print-identity-token)" https://SERVICE_URL/api/v1/services
```

With a service account, the token carries the service URL as its audience. Your account needs
`roles/iam.serviceAccountTokenCreator` on that service account:

```sh
TOKEN=$(gcloud auth print-identity-token \
  --impersonate-service-account=SERVICE_ACCOUNT@PROJECT_ID.iam.gserviceaccount.com \
  --audiences=https://SERVICE_URL)
curl -fsS -H "Authorization: Bearer ${TOKEN}" https://SERVICE_URL/api/v1/services
```

## Go, on Google Cloud

`dev/clientexample/main.go` reads an identity token from the metadata server and calls the service. Run it on
a Google Cloud machine whose service account has `roles/run.invoker`. The audience of the token is the value of
`-url`: the service URL, without a path.

```sh
go run ./dev/clientexample -url https://SERVICE_URL
```

## Node, 22 or newer, on Google Cloud

Save it as `client.mjs`. The audience is again the service URL, without a path.

```js
const url = "https://SERVICE_URL";
const meta = new URL("http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/identity");
meta.searchParams.set("audience", url);
const tokenRes = await fetch(meta, { headers: { "Metadata-Flavor": "Google" } });
if (!tokenRes.ok) throw new Error(`metadata server: ${tokenRes.status}`);
const token = (await tokenRes.text()).trim();
const res = await fetch(`${url}/api/v1/services`, { headers: { Authorization: `Bearer ${token}` } });
if (!res.ok) throw new Error(`service: ${res.status}`);
console.log(await res.text());
```

## Notes

- The metadata server only answers on Google Cloud, never on a workstation.
- An identity token lives about one hour: ask for a new one, do not store it.
- A 401 or 403 comes from Cloud Run, before the application, so its body is not the JSON error of the API.
