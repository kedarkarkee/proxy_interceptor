# Flutter / Dio client setup

The app's Dio adapter today:

```dart
..httpClientAdapter = IOHttpClientAdapter(
  createHttpClient: () {
    final client = HttpClient();
    client.badCertificateCallback = (_, _, _) => true;
    if (flavor.isDev) client.findProxy = _findQaProxy;
    return client;
  },
  validateCertificate: (_, _, _) => true,
)
```

## Why the app has to set the proxy itself

`dart:io`'s `HttpClient` **does not read the phone's Wi-Fi proxy setting**. Traffic only reaches
Proxy Interceptor through `findProxy`, which must return exactly:

```dart
String _findQaProxy(Uri uri) => 'PROXY 192.168.1.9:8888';   // "PROXY host:port"
```

Return `'DIRECT'` to bypass. `'PROXY host:port; DIRECT'` falls back to a direct connection if the proxy is
down — convenient, but a broken setup then goes unnoticed, so prefer the strict form during QA.

### Don't hard-code the address
Every QA laptop has a different address. Read it from a dev-only setting stored on the device
(e.g. `shared_preferences`), entered by hand or scanned from the QR code on the Setup screen
(the QR contains `host:port`):

```dart
String _findQaProxy(Uri uri) {
  final hostPort = QaSettings.proxy;          // e.g. "192.168.1.9:8888", or null
  return (hostPort == null || hostPort.isEmpty) ? 'DIRECT' : 'PROXY $hostPort';
}
```

`createHttpClient` runs once per adapter, so if the setting changes at runtime either recreate the Dio
instance or keep `findProxy` reading the current value (as above — it is called per request).

## No certificate install needed

HTTPS through the proxy uses a certificate minted by Proxy Interceptor. The adapter accepts it because
`badCertificateCallback` and `validateCertificate` return `true`. HTTP/2 is not used by `dart:io`, which
suits the proxy (it speaks HTTP/1.1 to the app).

## ⚠️ Gate the certificate bypass to dev builds

In the snippet above **only `findProxy` is gated on `flavor.isDev`**. `badCertificateCallback` and
`validateCertificate` returning `true` in **production** disables TLS certificate checking for real users:
anyone on the same Wi-Fi could read or modify their traffic. Gate all three:

```dart
..httpClientAdapter = IOHttpClientAdapter(
  createHttpClient: () {
    final client = HttpClient();
    if (flavor.isDev) {
      client.findProxy = _findQaProxy;
      client.badCertificateCallback = (_, _, _) => true;
    }
    return client;
  },
  validateCertificate: flavor.isDev ? (_, _, _) => true : null,
)
```

## Device identification: `X-QA-Device`

Proxy Interceptor groups traffic by the `X-QA-Device` request header (the header name can be changed in
`config.json` → `proxy.deviceHeader`). The value is shown as the device name, survives IP changes, and is
exported in HAR as `_device`. The header is forwarded to the server unchanged.

- **ASCII only.** `dart:io` throws `FormatException: Invalid HTTP header field value` for characters like
  `·` or emoji. Use e.g. `Pixel 7 | Android 15 | v2.3.1 (412)`.
- **Make it unique per physical device** if QA have identical phones (append a short install ID), otherwise
  they are merged into one device.
- Typical construction (dev flavor only) with `device_info_plus` / `package_info_plus`:

```dart
dio.options.headers['X-QA-Device'] = '${model} | ${os} ${osVersion} | v${version} (${build})';
```

Requests that don't carry the header are attributed to the last device seen from the same IP.

## Capturing traffic outside Dio (optional)

Image loaders (`Image.network`, `cached_network_image`), `package:http` and `dart:io` WebSockets create their
own `HttpClient`, so they bypass the Dio adapter's `findProxy`. To route **all** of the app's traffic through
the proxy in dev builds:

```dart
class QaHttpOverrides extends HttpOverrides {
  @override
  HttpClient createHttpClient(SecurityContext? context) {
    final client = super.createHttpClient(context);
    client.findProxy = _findQaProxy;
    client.badCertificateCallback = (_, _, _) => true;
    return client;
  }
}

void main() {
  if (flavor.isDev) HttpOverrides.global = QaHttpOverrides();
  runApp(const App());
}
```

## Verified behaviour

`test/dart_client/bin/e2e.dart` uses exactly this Dio configuration and is run by `make e2e`. It checks
decrypted GET/POST with query and headers, JSON and multipart bodies, gzip, 404, plain HTTP and a WebSocket
(attributed to the device by IP).
