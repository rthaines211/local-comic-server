// SpinRack's own code against this server: every request the app can make to
// LCS, its library copy (mirror), its waiting list and its downloads. First
// with the older server the library is from, then, as after an update of LCS,
// with the newer one on the same library. run.sh says how to run it.
//
// It writes what each server answered, as SpinRack understood it, to OUT.
import 'dart:convert';
import 'dart:io';

import 'package:crypto/crypto.dart';
import 'package:drift/native.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/io_client.dart';
import 'package:comic_reader_app/models/bookmark.dart';
import 'package:comic_reader_app/models/chapter.dart';
import 'package:comic_reader_app/models/reading_queue.dart';
import 'package:comic_reader_app/models/smart_filter.dart';
import 'package:comic_reader_app/services/api_client.dart';
import 'package:comic_reader_app/services/app_logger.dart';
import 'package:comic_reader_app/services/download_manager.dart';
import 'package:comic_reader_app/services/mirror/mirror_database.dart';
import 'package:comic_reader_app/services/mirror/sync_engine.dart';
import 'package:comic_reader_app/services/sync_queue.dart';

const password = 'the right password';

/// Notes every request and what the server said to it.
class Noting extends http.BaseClient {
  final http.Client inner = IOClient(HttpClient());
  final seen = <String, int>{};
  @override
  Future<http.StreamedResponse> send(http.BaseRequest r) async {
    final res = await inner.send(r);
    final path = r.url.path
        .replaceAllMapped(RegExp(r'^/(comics|library|series|review|arcs|queues|collections|smart-filters|reading|creators)/(?!refresh|batch|sessions|search|lookup|issues|volumes)[^/]+'),
            (m) => '/${m[1]}/{id}')
        .replaceAll(RegExp(r'pages/\d+'), 'pages/{n}')
        .replaceAll(RegExp(r'(creators/(issues|volumes)|series)/[^{/][^/]*$'), r'…/{id}');
    final key = '${r.method} $path${r.url.hasQuery ? '?${r.url.queryParameters.keys.join('&')}' : ''} ${res.statusCode}';
    seen[key] = (seen[key] ?? 0) + 1;
    return res;
  }
}

Future<Process> serve(String program, String dir, int port) async {
  final config = File('$dir/data/config.yaml')
    ..writeAsStringSync(jsonEncode({
      'port': port,
      'comic_dirs': ['$dir/a', '$dir/b'],
      'db_path': '$dir/data/gutter.db',
      'cover_dir': '$dir/data/covers',
      'localcv_db_path': '$dir/data/localcv.db',
      'writeback_disabled': true,
    }));
  final p = await Process.start(program, ['-config', config.path],
      workingDirectory: '$dir/data', environment: {'GUTTER_PASSWORD': password});
  final log = File('$dir/data/server.log').openWrite(mode: FileMode.append);
  p.stdout.listen(log.add);
  p.stderr.listen(log.add);
  for (var i = 0; i < 200; i++) {
    try {
      if ((await http.get(Uri.parse('http://127.0.0.1:$port/healthz'))).statusCode == 200) return p;
    } catch (_) {}
    await Future.delayed(const Duration(milliseconds: 50));
  }
  throw 'the server did not start: ${File('$dir/data/server.log').readAsStringSync()}';
}

/// All of the app's copy of the library.
Future<Map<String, dynamic>> mirror(MirrorDatabase db) async {
  final all = <String, dynamic>{};
  for (final t in db.allTables) {
    final rows = await db.customSelect('SELECT * FROM ${t.actualTableName}').get();
    all[t.actualTableName] = [
      for (final r in rows)
        {
          for (final e in r.data.entries)
            e.key: e.value is String && (e.value as String).startsWith('{') ? jsonDecode(e.value as String) : e.value
        }
    ];
  }
  return all;
}

void main() {
  final env = Platform.environment;
  final dir = env['LIBRARY']!;

  test('SpinRack and both servers', () async {
    await AppLogger.init(logDirFactory: () async => null);
    final db = MirrorDatabase(NativeDatabase.memory());
    final queue = SyncQueue(queuePath: '$dir/outbox.json');
    final report = <String, dynamic>{};
    var turn = 0;

    for (final (name, program) in [('older', env['OLD_SERVER']!), ('newer', env['NEW_SERVER']!)]) {
      turn++;
      const port = 18765;
      final base = 'http://127.0.0.1:$port';
      final server = await serve(program, dir, port);
      final web = Noting();
      final headers = {'Authorization': 'Basic ${base64Encode(utf8.encode('spinrack:$password'))}'};
      final api = ApiClient(baseUrl: base, deviceId: 'ipad-1', httpClient: web, authHeaders: headers);
      final said = <String, dynamic>{};
      Future<T?> ask<T>(String what, Future<T> Function() f, [Object? Function(T)? show]) async {
        try {
          final v = await f();
          said[what] = show == null ? 'ok' : show(v);
          return v;
        } catch (e) {
          said[what] = 'FAILED: $e';
          return null;
        }
      }

      // Connecting, with the wrong password and the right one.
      final wrong = ApiClient(baseUrl: base, deviceId: 'ipad-1', httpClient: web,
          authHeaders: {'Authorization': 'Basic ${base64Encode(utf8.encode('spinrack:wrong'))}'});
      await ask('connect, wrong password', () => wrong.probeStatus(), (v) => v);
      await ask('connect', () => api.probeStatus(), (v) => v);
      await ask('check connection', () => api.checkConnection(), (v) => v);

      // The library, the way the app gets it: what waited goes first.
      final engine = SyncEngine(db: db, client: api, queue: queue);
      await api.refreshLibrary();
      for (var i = 0; i < 300; i++) {
        await Future.delayed(const Duration(milliseconds: 100));
        final st = await http.get(Uri.parse('$base/library/refresh/status'), headers: headers);
        final m = jsonDecode(st.body) as Map<String, dynamic>;
        if (m['is_scanning'] == false && !'${m['last_scan_at']}'.startsWith('0001')) break;
      }
      await ask('sync', () => engine.sync(force: true));
      report['$name mirror'] = await mirror(db);

      final series = await ask('library', () => api.fetchLibrary(), (l) => {for (final s in l) s.id: s.name}) ?? [];
      for (final sort in ['name', 'recent', 'recently_read', 'unread', 'year', 'publisher']) {
        await ask('library by $sort', () => api.fetchLibrary(sort: sort), (l) => l.length);
      }
      await ask('scan status', () => api.getScanStatus());
      final comics = <String, String>{};
      for (final s in series) {
        await ask('series ${s.id}', () => api.fetchSeriesDetail(s.id), (d) {
          for (final i in d.issues) {
            comics[i.id] = i.name;
          }
          return [for (final i in d.issues) '${i.name} | ${i.number} | ${i.status} | ${i.currentPage}'];
        });
      }
      String comic(String part) => comics.entries.firstWhere((e) => e.value.contains(part)).key;
      final saga = comic('Saga 002');
      final odd = comic('Odd Pages 001');

      // Reading: pages, covers, places.
      for (final id in comics.keys) {
        await ask('info ${comics[id]}', () => api.getComicInfo(id), (i) => i.pageCount);
        await ask('manifest ${comics[id]}', () => api.fetchPageManifest(id), (l) => '$l');
      }
      for (final path in ['pages/0', 'pages/5', 'pages/0/thumbnail', 'cover']) {
        final res = await web.get(Uri.parse('$base/comics/${Uri.encodeComponent(odd)}/$path'), headers: headers);
        said['Odd Pages 001 $path'] = '${res.statusCode} ${res.headers['content-type']}';
      }
      for (final s in series) {
        final res = await web.get(Uri.parse('$base/library/${Uri.encodeComponent(s.id)}/cover'), headers: headers);
        said['cover of ${s.id}'] = '${res.statusCode} ${res.headers['content-type']}';
      }
      await ask('reading list', () => api.getReadingList(), (l) => {for (final p in l) comics[p.comicId] ?? p.comicId: '${p.currentPage} of ${p.totalPages}'});
      // A page turn sends no bookmarks: 1.2 then sends an empty list.
      await ask('a page turn', () => api.updateProgress(comicId: comic('Saga 003'), currentPage: turn, totalPages: 6));
      await ask('a bookmark', () => api.updateProgress(comicId: comic('Batman 002'), currentPage: 2, totalPages: 6,
          bookmarks: [Bookmark(id: '', comicId: '', createdAt: DateTime.now(), pageNum: turn, note: 'from $name')]));
      await ask('an older place comes late', () => api.updateProgress(comicId: comic('Saga 003'), currentPage: 5, totalPages: 6,
          readAtMs: DateTime.now().subtract(const Duration(days: 2)).millisecondsSinceEpoch));
      await ask('mark read', () => api.batchUpdateProgress([{'comic_id': comic('Thor 002'), 'current_page': 6, 'total_pages': 6}]));
      await ask('mark unread', () => api.batchDeleteProgress([comic('Thor 001')]));
      await ask('a session', () => api.postReadingSession(comicId: saga, seriesId: 'saga-2012', startedAt: DateTime.now(), pagesRead: 3, durationS: 90 + turn));
      await ask('a short session', () => api.postReadingSession(comicId: saga, seriesId: 'saga-2012', startedAt: DateTime.now(), pagesRead: 1, durationS: 5 + turn));

      // Lists.
      await ask('settings', () => api.getSettings(), (s) => s.toJson());
      await ask('save settings', () async => api.updateSettings(await api.getSettings()));
      await ask('collections', () => api.fetchCollections(), (l) => {for (final c in l) c.name: c.seriesIds});
      final made = await ask('make a collection', () => api.createCollection(name: 'New $name', icon: 'star', color: '#112233'));
      if (made != null) {
        await ask('add to a collection', () => api.addSeriesToCollection(made, 'saga-2012'));
        await ask('add more', () => api.addSeriesToCollection(made, 'one-piece'));
        await ask('put it in order', () => api.reorderCollectionSeries(made, ['one-piece', 'saga-2012']));
        await ask('take out', () => api.removeSeriesFromCollection(made, 'one-piece'));
        await ask('rename a collection', () => api.updateCollection(id: made, name: 'Newer $name', icon: 'star', color: '#112233'));
        await ask('delete a collection', () => api.deleteCollection(made));
      }
      await ask('save a queue', () => api.putQueue(ReadingQueue(id: 'q-$name', name: 'Queue $name', icon: 'bolt', color: '#112233', position: 3, createdAt: DateTime.now(), updatedAt: DateTime.now(), seriesIds: ['saga-2012', 'hellboy-1994'])));
      await ask('save an arc', () => api.putUserArc('arc-$name', 'Order $name', [saga, odd]));
      await ask('delete a queue', () async { await api.putQueue(ReadingQueue(id: 'q-x', name: 'X', icon: 'bolt', color: '#112233', position: 4, createdAt: DateTime.now(), updatedAt: DateTime.now(), seriesIds: ['saga-2012'])); await api.deleteQueue('q-x'); });
      await ask('delete an arc', () async { await api.putUserArc('arc-x', 'X', [saga]); await api.deleteUserArc('arc-x'); });
      final lists = await ask('smart lists', () => api.fetchSmartFilters(), (l) => [for (final f in l) f.name]) ?? [];
      for (final f in lists) {
        await ask('smart list ${f.name}', () => api.fetchSmartFilterSeries(f.id), (l) => [for (final s in l) s.id]..sort());
      }
      if (lists.isNotEmpty) {
        final id = await ask('make a smart list', () => api.createSmartFilter(lists.first));
        if (id != null) {
          await ask('change a smart list', () => api.updateSmartFilter(id, lists.first));
          await ask('delete a smart list', () => api.deleteSmartFilter(id));
        }
      }
      for (final facet in ['publisher', 'writer', 'genre', 'year']) {
        await ask('facet $facet', () => api.fetchFacet(facet), (l) => {for (final v in l) v.value: v.count});
      }
      await ask('stats', () => api.fetchStatsSummary());
      await ask('stats history', () => api.fetchStatsHistory(limit: 100), (h) => h.total);
      await ask('browse', () => api.browse(), (l) => [for (final f in l) f.name]);
      await ask('search', () => api.search('Saga'), (l) => [for (final f in l) f.name]);
      await ask('creators', () => api.fetchCreators(), (l) => l.length);
      await ask('look up a creator', () => api.lookupCreator('Oda'), (l) => l.length);
      await ask('credits', () => api.fetchIssueCredits(saga), (l) => l?.length);
      await ask('review', () => api.fetchReviewQueue(), (r) => [for (final i in r.items) i.seriesId]);
      final hits = await ask('review search', () => api.searchReviewVolumes('Hellboy'), (l) => [for (final v in l) v.name]);
      await ask('balloons of a page', () => api.getPageBubbles(saga, 0), (v) => v);
      await ask('change a comic', () => api.patchComicMetadata(saga, {'title': 'Title $name'}));
      await ask('change a series', () => api.patchSeriesMetadata('odd-pages', {'publisher': 'Me'}));
      await ask('name patterns', () => api.fetchRenameTemplates(), (m) => m.toString());

      await ask('raw series', () => api.fetchSeriesRaw('saga-2012'), (m) => (m['issues'] as List).length);
      await ask('save chapters', () => api.updateProgress(comicId: comic('Batman 001'), currentPage: 1, totalPages: 6,
          chapters: [Chapter.create(comicId: comic('Batman 001'), pageNum: turn, title: 'Part $name')]));
      await ask('look for chapters', () => api.detectChapters(saga), (r) => r.candidates.length);
      await ask('flag a page', () => api.flagPage(saga, 1, reason: 'order', zoom: 'panels'));
      await ask('balloon order of a page without balloons', () => api.putBubbleOrder(saga, 0, [2, 1]));
      if (hits != null && hits.isNotEmpty) await ask('pick a match', () => api.pinReviewVolume('hellboy-1994', hits.first));
      await ask('confirm a match again', () => api.confirmReview('hellboy-1994'));
      await ask('no match', () => api.dontMatchReview('ast-rix'));
      await ask('save name patterns', () async => api.saveRenameTemplates(await api.fetchRenameTemplates()));
      await ask('try names on a series', () => api.applyTemplate('saga-2012', dryRun: true), (l) => l.length);

      // Downloads.
      final folder = Directory('$dir/downloads-$name')..createSync();
      final manager = DownloadManager(baseDir: folder.path, httpClient: web, authFor: (_) => headers);
      await manager.init();
      for (final part in ['Odd Pages 001', 'Odd Pages 002', 'Batman Annual 001', 'rix 01']) {
        final id = comic(part);
        manager.enqueue(comicId: id, sourceId: 'src', seriesId: 's', seriesName: 'S', comicName: part,
            comicUrl: '$base/comics/${Uri.encodeComponent(id)}', headers: const {'X-Device-ID': 'ipad-1'});
      }
      bool busy() => ['Odd Pages 001', 'Odd Pages 002', 'Batman Annual 001', 'rix 01']
          .any((c) => !File('${folder.path}/downloads/src/${comic(c)}/metadata.json').existsSync());
      for (var i = 0; i < 100 && busy(); i++) {
        await Future.delayed(const Duration(milliseconds: 100));
      }
      for (final part in ['Odd Pages 001', 'Odd Pages 002', 'Batman Annual 001', 'rix 01']) {
        final pages = Directory('${folder.path}/downloads/src/${comic(part)}/pages');
        said['download $part'] = !pages.existsSync()
            ? 'FAILED'
            : (pages.listSync().whereType<File>().toList()..sort((a, b) => a.path.compareTo(b.path)))
                .map((f) => '${f.uri.pathSegments.last} ${md5.convert(f.readAsBytesSync()).toString().substring(0, 6)}').toList();
      }
      manager.dispose();

      // What waited while the server was away, and a second sync.
      await queue.enqueue({'type': 'progress', 'queued_at': DateTime.now().toIso8601String(),
          'payload': {'comic_id': comic('One Piece v02'), 'current_page': turn + 1, 'total_pages': 6}});
      await queue.enqueue({'type': 'progress_delete', 'payload': {'comic_id': comic('Hellboy 002')}});
      await ask('second sync', () => engine.sync(force: true));
      await ask('left waiting', () => queue.pendingCount, (n) => n);
      await ask('rename a comic', () => api.renameComic(comic('Batman 002'), turn == 1 ? 'Batman 002 renamed.cbz' : 'Batman 002.cbz'), (m) => m['name']);
      await ask('rename a folder', () => api.renameSeriesFolder('odd-names', 'Odd Names'), (m) => m['id']);
      await ask('sync after a rename', () => engine.sync(force: true));
      report['$name mirror after'] = await mirror(db);

      report['$name said'] = said;
      report['$name requests'] = web.seen;
      server.kill(ProcessSignal.sigterm);
      await server.exitCode;
      if (turn == 1) {
        // Read offline while LCS updates.
        await queue.enqueue({'type': 'progress', 'queued_at': DateTime.now().toIso8601String(),
            'payload': {'comic_id': saga, 'current_page': 5, 'total_pages': 6}});
      }
    }
    File(env['OUT']!).writeAsStringSync(const JsonEncoder.withIndent(' ').convert(report));
    await db.close();
  }, timeout: const Timeout(Duration(minutes: 3)));
}
