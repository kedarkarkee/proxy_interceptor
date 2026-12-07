// Mimics the Flutter app's Dio configuration and sends a set of requests
// through Proxy Interceptor. Driven by internal/e2e (go test -tags e2e).
//
// Env:
//   QA_PROXY      host:port of the proxy, e.g. 127.0.0.1:8888
//   UPSTREAM      https://127.0.0.1:PORT (self-signed test server)
//   UPSTREAM_HTTP http://127.0.0.1:PORT
import 'dart:convert';
import 'dart:io';

import 'package:dio/dio.dart';
import 'package:dio/io.dart';

final proxy = Platform.environment['QA_PROXY']!;
final upstream = Platform.environment['UPSTREAM']!;
final upstreamHttp = Platform.environment['UPSTREAM_HTTP']!;

String _findQaProxy(Uri uri) => 'PROXY $proxy';

HttpClient createClient() {
  final client = HttpClient();
  client.badCertificateCallback = (_, _, _) => true;
  client.findProxy = _findQaProxy; // flavor.isDev
  return client;
}

Future<void> main() async {
  final dio = Dio(BaseOptions(headers: {'X-QA-Device': 'Pixel 7 | Android 15 | v2.3.1 (412)'}))
    ..httpClientAdapter = IOHttpClientAdapter(
      createHttpClient: createClient,
      validateCertificate: (_, _, _) => true,
    );
  final results = <String, Object?>{};

  final users = await dio.get('$upstream/api/users',
      queryParameters: {'page': 1, 'q': 'a b'},
      options: Options(headers: {'X-Request-Id': 'e2e-1', 'Authorization': 'Bearer t0k'}));
  results['users'] = users.data['users'].length;

  final login = await dio.post('$upstream/api/login', data: {'user': 'qa', 'password': 'secret'});
  results['login'] = login.data['token'];

  final form = FormData.fromMap({
    'title': 'avatar',
    'file': MultipartFile.fromBytes(utf8.encode('fake-png-bytes'), filename: 'me.png'),
  });
  final upload = await dio.post('$upstream/upload', data: form);
  results['upload'] = upload.data['received'];

  final gz = await dio.get('$upstream/gzip');
  results['gzip'] = gz.data['compressed'];

  try {
    await dio.get('$upstream/missing');
  } on DioException catch (e) {
    results['missing'] = e.response?.statusCode;
  }

  final plain = await dio.put('$upstreamHttp/plain', data: 'hello plain');
  results['plain'] = plain.data;

  // WebSocket over the same proxy/cert settings.
  final wsUrl = upstream.replaceFirst('https', 'wss');
  final ws = await WebSocket.connect('$wsUrl/ws', customClient: createClient());
  ws.add('ping from dart');
  results['ws'] = await ws.first;
  await ws.close();

  dio.close(force: true);
  print(jsonEncode(results));
}
