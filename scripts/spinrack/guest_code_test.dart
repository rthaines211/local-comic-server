// A guest code for one collection, used by SpinRack's own code: connecting,
// its copy of the library, a page, a cover, a download, a place that stays on
// the device, and the end of the code. docs/SPINRACK.md says how to run it.
//
// SERVER is LCS's program, LIBRARY an empty folder, TESTDATA the server/testdata
// folder of this repo.
import 'dart:convert';
import 'dart:io';

import 'package:drift/native.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/io_client.dart';
import 'package:comic_reader_app/services/api_client.dart';
import 'package:comic_reader_app/services/app_logger.dart';
import 'package:comic_reader_app/services/download_manager.dart';
import 'package:comic_reader_app/services/mirror/mirror_database.dart';
import 'package:comic_reader_app/services/mirror/sync_engine.dart';
import 'package:comic_reader_app/services/sync_queue.dart';

const port = 18766;
const base = 'http://127.0.0.1:$port';

Map<String, String> login(String password) =>
    {'Authorization': 'Basic ${base64Encode(utf8.encode('spinrack:$password'))}'};

void main() {
  final env = Platform.environment;
  final dir = env['LIBRARY']!;
  final owner = login('the right password');
  final web = IOClient(HttpClient());

  Future<dynamic> ask(String method, String path, [Object? body]) async {
    final r = http.Request(method, Uri.parse('$base$path'))..headers.addAll(owner);
    if (body != null) {
      r.headers['Content-Type'] = 'application/json';
      r.body = jsonEncode(body);
    }
    final res = await http.Response.fromStream(await web.send(r));
    expect(res.statusCode, lessThan(300), reason: '$method $path: ${res.body}');
    return res.body.isEmpty ? null : jsonDecode(res.body);
  }

  Future<void> scan() async {
    // An empty library scans by itself when LCS starts.
    for (var i = 0; i < 300; i++) {
      await Future.delayed(const Duration(milliseconds: 100));
      final m = await ask('GET', '/library/refresh/status');
      if (m['is_scanning'] == false && !'${m['last_scan_at']}'.startsWith('0001')) return;
    }
    fail('the scan never ended');
  }

  void comic(String series, String name) {
    final to = File('$dir/comics/$series/$name.cbz')..parent.createSync(recursive: true);
    File('${env['TESTDATA']}/test.cbz').copySync(to.path);
  }

  test('a guest code opens one collection in SpinRack, and then ends', () async {
    comic('Saga', 'Saga 001');
    comic('Saga', 'Saga 002');
    comic('Private Eye', 'Private Eye 001');
    File('$dir/config.yaml').writeAsStringSync(jsonEncode({
      'port': port,
      'comic_dirs': ['$dir/comics'],
      'db_path': '$dir/gutter.db',
    }));
    final server = await Process.start(env['SERVER']!, ['-config', '$dir/config.yaml'],
        workingDirectory: dir, environment: {'GUTTER_PASSWORD': 'the right password'});
    addTearDown(() => server.kill());
    server.stdout.drain<void>();
    server.stderr.drain<void>();
    for (var i = 0; i < 200; i++) {
      try {
        if ((await web.get(Uri.parse('$base/healthz'))).statusCode == 200) break;
      } catch (_) {}
      await Future.delayed(const Duration(milliseconds: 50));
    }
    await scan();

    final all = {for (final s in (await ask('GET', '/library')) as List) s['name']: s['id']};
    expect(all.keys, containsAll(['Saga', 'Private Eye']));
    final made = await ask('POST', '/collections', {'name': 'For a friend', 'icon': 'star', 'color': '#112233'});
    await ask('POST', '/collections/${made['id']}/series', {'series_id': all['Saga']});
    // A place of the owner's: a visitor never gets it.
    final sagas = (await ask('GET', '/library/${all['Saga']}'))['issues'] as List;
    final first = sagas[0]['id'] as String, second = sagas[1]['id'] as String;
    await ask('PUT', '/reading/${Uri.encodeComponent(second)}', {'current_page': 2, 'total_pages': 3});
    final other = ((await ask('GET', '/library/${all['Private Eye']}'))['issues'] as List)[0]['id'] as String;
    final lent = await ask('POST', '/lending', {'collection_id': made['id']});

    // What SpinRack does with the scanned code: the key is its password.
    await AppLogger.init(logDirFactory: () async => null);
    final headers = login(lent['key']);
    final api = ApiClient(baseUrl: base, deviceId: 'visitor-ipad', httpClient: web, authHeaders: headers);
    expect(await api.probeStatus(), 200, reason: 'Connect');
    expect(await api.checkConnection(), isTrue);

    final db = MirrorDatabase(NativeDatabase.memory());
    addTearDown(db.close);
    final queue = SyncQueue(queuePath: '$dir/outbox.json');
    final engine = SyncEngine(db: db, client: api, queue: queue);
    Future<List<Map<String, dynamic>>> rows(String table) async =>
        [for (final r in await db.customSelect('SELECT * FROM $table').get()) r.data];
    Future<String> everything() async => [for (final t in db.allTables) '${await rows(t.actualTableName)}'].join('\n');

    await engine.sync(force: true);
    expect(await everything(), contains('Saga 001'));
    expect(await everything(), isNot(contains('Private')));
    expect(await rows(db.progressRows.actualTableName), isEmpty, reason: "the owner's places");
    expect([for (final s in await api.fetchLibrary()) s.name], ['Saga']);

    // Reading.
    Future<int> get(String id, String what) async =>
        (await web.get(Uri.parse('$base/comics/${Uri.encodeComponent(id)}/$what'), headers: headers)).statusCode;
    for (final what in ['cover', 'pages/0', 'pages/0/thumbnail', 'info']) {
      expect(await get(first, what), 200, reason: what);
      expect(await get(other, what), 404, reason: what);
    }
    expect((await api.getComicInfo(first)).pageCount, greaterThan(0));

    // A page turn: kept on the device, refused by LCS, and never stuck.
    await db.saveProgressLocal(comicId: first, currentPage: 1, totalPages: 3);
    await queue.enqueue({'type': 'progress', 'queued_at': DateTime.now().toIso8601String(),
        'payload': {'comic_id': first, 'current_page': 1, 'total_pages': 3}});
    await engine.sync(force: true);
    expect(await queue.pendingCount, 0);
    expect([for (final p in await rows(db.progressRows.actualTableName)) '${p['comic_id']} ${p['current_page']}'], ['$first 1']);
    final owners = (await ask('GET', '/sync?since=0'))['progress'] as List;
    expect([for (final p in owners) p['comic_id']], [second], reason: "the owner's own places stay as they were");

    // A download.
    final folder = Directory('$dir/downloads')..createSync();
    final manager = DownloadManager(baseDir: folder.path, httpClient: web, authFor: (_) => headers);
    await manager.init();
    manager.enqueue(comicId: first, sourceId: 'src', seriesId: 's', seriesName: 'Saga', comicName: 'Saga 001',
        comicUrl: '$base/comics/${Uri.encodeComponent(first)}', headers: const {'X-Device-ID': 'visitor-ipad'});
    final done = File('${folder.path}/downloads/src/$first/metadata.json');
    for (var i = 0; i < 100 && !done.existsSync(); i++) {
      await Future.delayed(const Duration(milliseconds: 100));
    }
    expect(Directory('${done.parent.path}/pages').listSync(), isNotEmpty);
    manager.dispose();

    // The collection changes: so does what the visitor has.
    await ask('POST', '/collections/${made['id']}/series', {'series_id': all['Private Eye']});
    await engine.sync(force: true);
    expect(await everything(), contains('Private Eye 001'));
    await ask('DELETE', '/collections/${made['id']}/series/${all['Private Eye']}');
    await engine.sync(force: true);
    expect(await everything(), isNot(contains('Private')));

    // The end.
    await ask('DELETE', '/lending/${lent['id']}');
    expect(await api.probeStatus(), 401);
    for (final what in ['cover', 'pages/0', 'info']) {
      expect(await get(first, what), 401, reason: what);
    }
    try {
      await engine.sync(force: true);
    } catch (_) {}
    expect(await everything(), contains('Saga 001'), reason: 'the list stays, only nothing opens');
    expect(done.existsSync(), isTrue, reason: 'what was downloaded stays on the device');
  }, timeout: const Timeout(Duration(minutes: 2)));
}
