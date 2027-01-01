import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:file_selector/file_selector.dart';
import 'package:material_ui/material_ui.dart';

const _canvas = Color(0xFF0B0E13);
const _panel = Color(0xFF121720);
const _line = Color(0xFF232D3B);
const _muted = Color(0xFF8491A3);
const _accent = Color(0xFF72E6C1);
const _blue = Color(0xFF77A8FF);

void main() => runApp(const WherebyControlApp());

class WherebyControlApp extends StatelessWidget {
  const WherebyControlApp({super.key});

  @override
  Widget build(BuildContext context) => MaterialApp(
        title: 'Whereby Control',
        debugShowCheckedModeBanner: false,
        theme: ThemeData(
          brightness: Brightness.dark,
          scaffoldBackgroundColor: _canvas,
          useMaterial3: true,
          colorScheme: const ColorScheme.dark(
            primary: _accent,
            secondary: _blue,
            surface: _panel,
            error: Color(0xFFFF7185),
          ),
          fontFamily: 'Inter',
          inputDecorationTheme: InputDecorationTheme(
            filled: true,
            fillColor: const Color(0xFF0E131B),
            hintStyle: const TextStyle(color: Color(0xFF657184), fontSize: 13),
            labelStyle: const TextStyle(color: _muted, fontSize: 12),
            contentPadding:
                const EdgeInsets.symmetric(horizontal: 15, vertical: 16),
            enabledBorder: OutlineInputBorder(
              borderRadius: BorderRadius.circular(13),
              borderSide: const BorderSide(color: _line),
            ),
            focusedBorder: OutlineInputBorder(
              borderRadius: BorderRadius.circular(13),
              borderSide: const BorderSide(color: _accent, width: 1.3),
            ),
            border: OutlineInputBorder(borderRadius: BorderRadius.circular(13)),
          ),
          textTheme: const TextTheme(
            headlineMedium: TextStyle(
                fontSize: 29, fontWeight: FontWeight.w700, letterSpacing: -0.7),
            titleLarge: TextStyle(fontSize: 18, fontWeight: FontWeight.w600),
            titleMedium: TextStyle(fontSize: 14, fontWeight: FontWeight.w600),
            bodyMedium: TextStyle(fontSize: 13, height: 1.45),
            bodySmall: TextStyle(fontSize: 11, height: 1.4),
          ),
        ),
        home: const ControlDashboard(),
      );
}

class BotOverrideDraft {
  BotOverrideDraft(this.index)
      : nickname = TextEditingController(text: 'Camera $index'),
        room = TextEditingController(),
        media = TextEditingController(),
        audio = TextEditingController();

  final int index;
  final TextEditingController nickname;
  final TextEditingController room;
  final TextEditingController media;
  final TextEditingController audio;

  void dispose() {
    nickname.dispose();
    room.dispose();
    media.dispose();
    audio.dispose();
  }
}

class ControlDashboard extends StatefulWidget {
  const ControlDashboard({super.key});

  @override
  State<ControlDashboard> createState() => _ControlDashboardState();
}

class _ControlDashboardState extends State<ControlDashboard> {
  final _room =
      TextEditingController(text: 'https://whereby.com/your-test-room');
  final _nickname = TextEditingController(text: 'Astra GPT Test');
  final _media = TextEditingController();
  final _audio = TextEditingController();
  final _logs = <String>[];
  final _overrides = <BotOverrideDraft>[];
  String _profile = 'standard';
  int _count = 2;
  int _joinInterval = 5;
  int _knockInterval = 5;
  int _duration = 30;
  bool _headless = false;
  bool _lowData = false;
  bool _rejoin = false;
  bool _waitForRoom = false;
  bool _testNoise = false;
  Process? _process;
  bool _starting = false;
  String _status = 'Готов к запуску';
  String? _error;
  DateTime? _startedAt;
  Timer? _clock;
  Duration _elapsed = Duration.zero;
  String _activePage = 'Обзор';
  String? _configPath;

  bool get _running => _process != null;

  @override
  void dispose() {
    _clock?.cancel();
    if (_process != null) _process!.kill(ProcessSignal.sigint);
    _room.dispose();
    _nickname.dispose();
    _media.dispose();
    _audio.dispose();
    for (final item in _overrides) {
      item.dispose();
    }
    super.dispose();
  }

  Future<void> _pickMedia(TextEditingController target,
      {bool audioOnly = false}) async {
    const videoGroup = XTypeGroup(
      label: 'Видео и изображения',
      extensions: [
        'mp4',
        'mov',
        'mkv',
        'webm',
        'gif',
        'png',
        'jpg',
        'jpeg',
        'webp'
      ],
    );
    const audioGroup = XTypeGroup(
        label: 'Аудио',
        extensions: ['mp3', 'wav', 'm4a', 'aac', 'ogg', 'flac']);
    final root = await _findProjectRoot();
    final sourceDirectory = root == null
        ? null
        : Directory('$root${Platform.pathSeparator}video-examples');
    final initialDirectory =
        sourceDirectory != null && await sourceDirectory.exists()
            ? sourceDirectory.path
            : null;
    final selected = await openFile(
      acceptedTypeGroups: audioOnly ? const [audioGroup] : const [videoGroup],
      initialDirectory: initialDirectory,
    );
    if (selected != null) setState(() => target.text = selected.path);
  }

  void _addOverride() {
    final next =
        _overrides.map((e) => e.index).fold<int>(1, (a, b) => a > b ? a : b) +
            1;
    if (next > _count) {
      setState(() => _error =
          'Сначала увеличь число ботов, чтобы добавить переопределение.');
      return;
    }
    setState(() {
      _error = null;
      _overrides.add(BotOverrideDraft(next));
    });
  }

  void _setBotCount(int value) {
    final highestOverride = _overrides.fold<int>(
        1, (highest, item) => item.index > highest ? item.index : highest);
    if (value < highestOverride) {
      setState(() => _error =
          'В конфиге есть особый бот №$highestOverride. Удали его или оставь число ботов не меньше.');
      return;
    }
    setState(() {
      _count = value;
      _error = null;
    });
  }

  String _quote(String value) => jsonEncode(value);

  String _makeConfig(String logPath) {
    final lines = <String>[
      'profile: $_profile',
      'bot:',
      '  room: ${_quote(_room.text.trim())}',
      '  nickname: ${_quote(_nickname.text.trim())}',
      '  count: $_count',
      '  join_interval: ${_joinInterval}s',
      '  join_timeout: 60s',
      '  duration: ${_duration}s',
      '  knock_interval: ${_knockInterval}s',
      '  rejoin_on_kick: $_rejoin',
      '  wait_for_room: $_waitForRoom',
      'browser:',
      '  headless: $_headless',
      '  low_data: $_lowData',
    ];
    final mediaPath = _media.text.trim();
    if (mediaPath.isEmpty) {
      lines.addAll(['media:', '  file: ""', '  test_noise: $_testNoise']);
    } else if (_audio.text.trim().isNotEmpty) {
      lines.addAll([
        'media:',
        '  video: ${_quote(mediaPath)}',
        '  audio: ${_quote(_audio.text.trim())}'
      ]);
    } else {
      lines.addAll(['media:', '  file: ${_quote(mediaPath)}']);
    }
    if (_overrides.isNotEmpty) {
      lines.add('bot_overrides:');
      for (final item in _overrides) {
        lines.add('  ${item.index}:');
        final nickname = item.nickname.text.trim();
        final room = item.room.text.trim();
        final media = item.media.text.trim();
        final audio = item.audio.text.trim();
        if (nickname.isNotEmpty) lines.add('    nickname: ${_quote(nickname)}');
        if (room.isNotEmpty) lines.add('    room: ${_quote(room)}');
        if (media.isNotEmpty && audio.isNotEmpty) {
          lines.addAll([
            '    media:',
            '      video: ${_quote(media)}',
            '      audio: ${_quote(audio)}'
          ]);
        } else if (media.isNotEmpty) {
          lines.addAll(['    media:', '      file: ${_quote(media)}']);
        }
      }
    }
    lines.addAll(['log:', '  file: ${_quote(logPath)}']);
    return '${lines.join('\n')}\n';
  }

  Future<String?> _findProjectRoot() async {
    final candidates = <String>[];
    final configured = Platform.environment['WHEREBY_BOTS_ROOT'];
    if (configured != null && configured.isNotEmpty) candidates.add(configured);
    var current = Directory.current;
    for (var i = 0; i < 7; i++) {
      candidates.add(current.path);
      if (current.parent.path == current.path) break;
      current = current.parent;
    }
    current = File(Platform.resolvedExecutable).parent;
    for (var i = 0; i < 7; i++) {
      candidates.add(current.path);
      if (current.parent.path == current.path) break;
      current = current.parent;
    }
    for (final path in candidates.toSet()) {
      final executable = File('$path${Platform.pathSeparator}bot');
      final chrome = File(
          '$path${Platform.pathSeparator}browser${Platform.pathSeparator}chrome-linux64${Platform.pathSeparator}chrome');
      if (await executable.exists() && await chrome.exists()) return path;
    }
    return null;
  }

  Future<void> _start() async {
    if (_running || _starting) return;
    final room = _room.text.trim();
    final roomPattern = RegExp(r'^https://whereby\.com/[A-Za-z0-9_-]+/?$');
    if (!roomPattern.hasMatch(room)) {
      setState(() => _error = 'Укажи адрес комнаты Whereby.');
      return;
    }
    if (_nickname.text.trim().isEmpty) {
      setState(() => _error = 'Имя бота не может быть пустым.');
      return;
    }
    if (_audio.text.trim().isNotEmpty && _media.text.trim().isEmpty) {
      setState(() => _error =
          'Для отдельного микрофона сначала выбери видео или изображение.');
      return;
    }
    for (final item in _overrides) {
      final overrideRoom = item.room.text.trim();
      if (overrideRoom.isNotEmpty && !roomPattern.hasMatch(overrideRoom)) {
        setState(() =>
            _error = 'Проверь адрес комнаты у особого бота №${item.index}.');
        return;
      }
      if (item.audio.text.trim().isNotEmpty && item.media.text.trim().isEmpty) {
        setState(() => _error =
            'У особого бота №${item.index} выбери видео вместе с отдельным аудио.');
        return;
      }
      final overrideExtension =
          item.media.text.trim().split('.').last.toLowerCase();
      if (item.audio.text.trim().isEmpty &&
          const {'gif', 'png', 'jpg', 'jpeg', 'webp', 'bmp', 'tif', 'tiff'}
              .contains(overrideExtension)) {
        setState(() =>
            _error = 'Для медиа бота №${item.index} выбери отдельное аудио.');
        return;
      }
    }
    final extension = _media.text.trim().split('.').last.toLowerCase();
    if (_audio.text.trim().isEmpty &&
        const {'gif', 'png', 'jpg', 'jpeg', 'webp', 'bmp', 'tif', 'tiff'}
            .contains(extension)) {
      setState(() => _error =
          'Для GIF или изображения выбери отдельное аудио либо видеофайл со звуком.');
      return;
    }
    final mediaPaths = <String, String>{
      'Видео': _media.text.trim(),
      'Аудио': _audio.text.trim(),
      for (final item in _overrides)
        'Медиа бота №${item.index}': item.media.text.trim(),
      for (final item in _overrides)
        'Аудио бота №${item.index}': item.audio.text.trim(),
    };
    for (final entry in mediaPaths.entries) {
      if (entry.value.isNotEmpty && !await File(entry.value).exists()) {
        setState(() => _error = '${entry.key}: файл не найден.');
        return;
      }
    }
    setState(() {
      _starting = true;
      _error = null;
      _status = 'Подготовка запуска';
    });
    final root = await _findProjectRoot();
    if (root == null) {
      setState(() {
        _starting = false;
        _status = 'Бинарник не найден';
        _error =
            'Сначала собери Go-бота и установи Chrome. Для другого каталога задай WHEREBY_BOTS_ROOT.';
      });
      return;
    }
    try {
      final configHome = Platform.environment['XDG_CONFIG_HOME'] ??
          '${Platform.environment['HOME']}/.config';
      final appDir =
          Directory('$configHome${Platform.pathSeparator}whereby-bots');
      await appDir.create(recursive: true);
      final logPath = '${appDir.path}${Platform.pathSeparator}bot.log';
      final configFile =
          File('${appDir.path}${Platform.pathSeparator}config.yaml');
      await configFile.writeAsString(_makeConfig(logPath));
      final process = await Process.start(
        '${Directory(root).path}${Platform.pathSeparator}bot',
        ['-config', configFile.path, '-profile', _profile],
        workingDirectory: root,
      );
      setState(() {
        _starting = false;
        _process = process;
        _status = 'Боты запускаются';
        _configPath = configFile.path;
        _startedAt = DateTime.now();
        _elapsed = Duration.zero;
      });
      _appendLog('UI · Запуск процесса ${process.pid}');
      process.stdout
          .transform(utf8.decoder)
          .transform(const LineSplitter())
          .listen(_appendLog);
      process.stderr
          .transform(utf8.decoder)
          .transform(const LineSplitter())
          .listen(_appendLog);
      _clock?.cancel();
      _clock = Timer.periodic(const Duration(seconds: 1), (_) {
        if (_startedAt != null && mounted) {
          setState(() => _elapsed = DateTime.now().difference(_startedAt!));
        }
      });
      unawaited(process.exitCode.then((code) {
        if (!mounted) {
          return;
        }
        setState(() {
          _process = null;
          _status = code == 0 ? 'Сессия завершена' : 'Завершено с ошибкой';
          _clock?.cancel();
        });
        _appendLog('UI · Процесс завершился с кодом $code');
      }));
    } catch (error) {
      setState(() {
        _starting = false;
        _status = 'Не удалось запустить';
        _error = '$error';
      });
    }
  }

  void _stop() {
    final process = _process;
    if (process == null) return;
    setState(() => _status = 'Останавливаем ботов');
    _appendLog('UI · Отправлен SIGINT');
    process.kill(ProcessSignal.sigint);
  }

  void _appendLog(String line) {
    if (!mounted) return;
    setState(() {
      _logs.insert(0, line.trimRight());
      if (_logs.length > 200) _logs.removeLast();
      if (line.contains('CONNECTED')) _status = 'Боты в комнате';
      if (line.contains('RATE_LIMITED')) _status = 'Whereby ограничил частоту';
    });
  }

  String get _elapsedLabel {
    final h = _elapsed.inHours.toString().padLeft(2, '0');
    final m = (_elapsed.inMinutes % 60).toString().padLeft(2, '0');
    final s = (_elapsed.inSeconds % 60).toString().padLeft(2, '0');
    return '$h:$m:$s';
  }

  @override
  Widget build(BuildContext context) => Scaffold(
        body: Row(
          children: [
            _Sidebar(
                active: _activePage,
                onSelect: (value) => setState(() => _activePage = value)),
            Expanded(
              child: Column(
                children: [
                  _TopBar(status: _status, running: _running),
                  Expanded(
                    child:
                        _activePage == 'Журнал' ? _logPage() : _dashboardPage(),
                  ),
                ],
              ),
            ),
          ],
        ),
      );

  Widget _dashboardPage() => LayoutBuilder(builder: (context, constraints) {
        final wide = constraints.maxWidth > 1180;
        return SingleChildScrollView(
          padding: const EdgeInsets.fromLTRB(34, 24, 34, 34),
          child: Center(
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 1480),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  _PageHeading(
                    title: 'Панель запуска',
                    subtitle:
                        'Настрой сессию и следи за подключением ботов в одном месте.',
                    trailing: _StatusPill(
                        label: _running ? 'СЕССИЯ АКТИВНА' : 'ЛОКАЛЬНЫЙ РЕЖИМ',
                        active: _running),
                  ),
                  const SizedBox(height: 23),
                  _StatsRow(
                      count: _count,
                      profile: _profile,
                      elapsed: _elapsedLabel,
                      running: _running),
                  const SizedBox(height: 20),
                  if (wide)
                    Row(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Expanded(flex: 7, child: _settingsCard()),
                          const SizedBox(width: 20),
                          Expanded(flex: 5, child: _rightColumn()),
                        ])
                  else ...[
                    _settingsCard(),
                    const SizedBox(height: 20),
                    _rightColumn(),
                  ],
                  if (_error != null) ...[
                    const SizedBox(height: 14),
                    _ErrorBanner(message: _error!),
                  ],
                  if (_configPath != null) ...[
                    const SizedBox(height: 14),
                    Text('Конфиг: $_configPath',
                        style: const TextStyle(color: _muted, fontSize: 11)),
                  ],
                ],
              ),
            ),
          ),
        );
      });

  Widget _settingsCard() => _Card(
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          const _SectionHeader(
              icon: Icons.tune_rounded,
              title: 'Настройки сессии',
              subtitle: 'Основные параметры запуска'),
          const SizedBox(height: 22),
          const _FieldLabel(label: 'КОМНАТА WHEREBY'),
          const SizedBox(height: 8),
          TextField(
              controller: _room,
              enabled: !_running,
              decoration: const InputDecoration(
                  prefixIcon: Icon(Icons.link_rounded, size: 19),
                  hintText: 'https://whereby.com/your-room')),
          const SizedBox(height: 18),
          const _FieldLabel(label: 'ИМЯ БОТА'),
          const SizedBox(height: 8),
          TextField(
              controller: _nickname,
              enabled: !_running,
              decoration: const InputDecoration(
                  prefixIcon: Icon(Icons.badge_outlined, size: 19),
                  hintText: 'Astra GPT Test')),
          const SizedBox(height: 20),
          Row(children: [
            const Expanded(child: _FieldLabel(label: 'ПРОФИЛЬ БРАУЗЕРА')),
            _ProfileToggle(
                value: _profile,
                enabled: !_running,
                onChanged: (value) => setState(() => _profile = value)),
          ]),
          const SizedBox(height: 18),
          Row(children: [
            Expanded(
                child: _NumberControl(
                    label: 'Боты',
                    value: _count,
                    min: 1,
                    max: 30,
                    enabled: !_running,
                    onChanged: _setBotCount)),
            const SizedBox(width: 12),
            Expanded(
                child: _NumberControl(
                    label: 'Интервал входа',
                    suffix: 'сек',
                    value: _joinInterval,
                    min: 0,
                    max: 60,
                    enabled: !_running,
                    onChanged: (v) => setState(() => _joinInterval = v))),
          ]),
          const SizedBox(height: 12),
          Row(children: [
            Expanded(
                child: _NumberControl(
                    label: 'Длительность',
                    suffix: 'сек',
                    value: _duration,
                    min: 10,
                    max: 3600,
                    enabled: !_running,
                    onChanged: (v) => setState(() => _duration = v))),
            const SizedBox(width: 12),
            Expanded(
                child: _NumberControl(
                    label: 'Повторный knock',
                    suffix: 'сек',
                    value: _knockInterval,
                    min: 3,
                    max: 120,
                    enabled: !_running,
                    onChanged: (v) => setState(() => _knockInterval = v))),
          ]),
          const SizedBox(height: 20),
          _SwitchRow(
              title: 'Открывать Chrome с окном',
              subtitle: 'Показывать каждую вкладку во время входа',
              value: !_headless,
              enabled: !_running,
              onChanged: (v) => setState(() => _headless = !v)),
          const Divider(height: 20, color: _line),
          _SwitchRow(
              title: 'Low Data Mode',
              subtitle: 'Снизить качество соединения в Whereby',
              value: _lowData,
              enabled: !_running,
              onChanged: (v) => setState(() => _lowData = v)),
          const Divider(height: 20, color: _line),
          _SwitchRow(
              title: 'Повторный вход после удаления',
              subtitle: 'Возвращать бота в комнату после кика',
              value: _rejoin,
              enabled: !_running,
              onChanged: (v) => setState(() => _rejoin = v)),
          const Divider(height: 20, color: _line),
          _SwitchRow(
              title: 'Наблюдатель перед запуском',
              subtitle: 'Ждёт допуска в комнату, затем запускает ботов',
              value: _waitForRoom,
              enabled: !_running,
              onChanged: (v) => setState(() => _waitForRoom = v)),
        ]),
      );

  Widget _rightColumn() => Column(children: [
        _mediaCard(),
        const SizedBox(height: 18),
        _overridesCard(),
        const SizedBox(height: 18),
        _launchCard(),
      ]);

  Widget _mediaCard() => _Card(
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          _SectionHeader(
            icon: Icons.perm_camera_mic_outlined,
            title: 'Камера и микрофон',
            subtitle: _profile == 'standard'
                ? 'Оригиналы из video-examples'
                : 'Источники из video-examples · профиль light',
          ),
          const SizedBox(height: 17),
          if (_media.text.trim().isEmpty) const _GreenPreview(),
          const SizedBox(height: 12),
          TextField(
            controller: _media,
            enabled: !_running,
            onChanged: (_) => setState(() {}),
            decoration: InputDecoration(
              labelText: 'Видео или изображение',
              hintText: 'MP4, GIF, PNG, JPG…',
              prefixIcon: const Icon(Icons.movie_outlined, size: 18),
              suffixIcon: IconButton(
                  tooltip: 'Выбрать видео или изображение',
                  onPressed: _running ? null : () => _pickMedia(_media),
                  icon: const Icon(Icons.folder_open_outlined, size: 18)),
            ),
          ),
          const SizedBox(height: 9),
          TextField(
            controller: _audio,
            enabled: !_running,
            onChanged: (_) => setState(() {}),
            decoration: InputDecoration(
              labelText: 'Отдельный микрофон · необязательно',
              hintText: 'MP3, WAV, M4A…',
              prefixIcon: const Icon(Icons.graphic_eq_rounded, size: 18),
              suffixIcon: IconButton(
                  tooltip: 'Выбрать аудио',
                  onPressed: _running
                      ? null
                      : () => _pickMedia(_audio, audioOnly: true),
                  icon: const Icon(Icons.folder_open_outlined, size: 18)),
            ),
          ),
          const SizedBox(height: 8),
          Text(
            _profile == 'standard'
                ? 'Исходник остаётся нетронутым. Для Chrome готовится временная камера.'
                : 'Исходник остаётся нетронутым. Light готовит временную облегчённую дорожку.',
            style: const TextStyle(color: _muted, fontSize: 11),
          ),
          const SizedBox(height: 4),
          const Text(
              'Видео со встроенным звуком или пара видео + аудио. Пустые поля включают зелёную камеру и тихий микрофон.',
              style: TextStyle(color: _muted, fontSize: 10)),
          if (_media.text.trim().isEmpty && _audio.text.trim().isEmpty) ...[
            const Divider(height: 22, color: _line),
            _SwitchRow(
                title: 'Громкий тестовый шум в микрофоне',
                subtitle: 'Включать белый шум вместо тишины',
                value: _testNoise,
                enabled: !_running,
                onChanged: (value) => setState(() => _testNoise = value)),
          ],
        ]),
      );

  Widget _overridesCard() => _Card(
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Row(children: [
            const Expanded(
                child: _SectionHeader(
                    icon: Icons.layers_outlined,
                    title: 'Особые боты',
                    subtitle: 'Свои имя, канал или медиафайл')),
            IconButton.filledTonal(
                tooltip: 'Добавить бота',
                onPressed: _running ? null : _addOverride,
                icon: const Icon(Icons.add_rounded)),
          ]),
          if (_overrides.isEmpty) ...[
            const SizedBox(height: 16),
            const _EmptyOverrides(),
          ] else ...[
            const SizedBox(height: 15),
            for (final override in _overrides) ...[
              _OverrideEditor(
                draft: override,
                enabled: !_running,
                onPickMedia: () => _pickMedia(override.media),
                onPickAudio: () => _pickMedia(override.audio, audioOnly: true),
                onRemove: () => setState(() {
                  _overrides.remove(override);
                  override.dispose();
                }),
              ),
              const SizedBox(height: 10),
            ],
          ],
        ]),
      );

  Widget _launchCard() => Container(
        padding: const EdgeInsets.all(19),
        decoration: BoxDecoration(
          borderRadius: BorderRadius.circular(20),
          gradient: const LinearGradient(
              begin: Alignment.topLeft,
              end: Alignment.bottomRight,
              colors: [
                Color(0xFF18312F),
                Color(0xFF13231F),
                Color(0xFF111B22)
              ]),
          border: Border.all(color: const Color(0xFF28544A)),
        ),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          const Text('Всё готово?',
              style: TextStyle(fontSize: 17, fontWeight: FontWeight.w700)),
          const SizedBox(height: 5),
          Text(
              _running
                  ? 'Сессия запущена · $_elapsedLabel'
                  : 'Запусти локальную сессию с текущими настройками.',
              style: const TextStyle(color: Color(0xFFB5C9C4), fontSize: 12)),
          const SizedBox(height: 16),
          SizedBox(
            width: double.infinity,
            child: FilledButton.icon(
              style: FilledButton.styleFrom(
                  backgroundColor: _running ? const Color(0xFF3B2630) : _accent,
                  foregroundColor: _running
                      ? const Color(0xFFFFA3AD)
                      : const Color(0xFF06231A),
                  padding: const EdgeInsets.symmetric(vertical: 16),
                  shape: RoundedRectangleBorder(
                      borderRadius: BorderRadius.circular(13))),
              onPressed: _running ? _stop : (_starting ? null : _start),
              icon: Icon(
                  _running
                      ? Icons.stop_circle_outlined
                      : (_starting
                          ? Icons.hourglass_top_rounded
                          : Icons.play_arrow_rounded),
                  size: 21),
              label: Text(
                  _running
                      ? 'Остановить сессию'
                      : (_starting ? 'Подготовка запуска…' : 'Запустить ботов'),
                  style: const TextStyle(fontWeight: FontWeight.w700)),
            ),
          ),
        ]),
      );

  Widget _logPage() => Padding(
        padding: const EdgeInsets.fromLTRB(34, 24, 34, 32),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          const _PageHeading(
              title: 'Журнал событий',
              subtitle:
                  'Вывод Go-процесса и состояние сессии в реальном времени.'),
          const SizedBox(height: 20),
          Expanded(
            child: _Card(
              child: _logs.isEmpty
                  ? const Center(
                      child: Text(
                          'Пока нет событий. Запусти сессию, чтобы увидеть журнал.',
                          style: TextStyle(color: _muted)))
                  : ListView.separated(
                      reverse: true,
                      itemCount: _logs.length,
                      separatorBuilder: (_, __) =>
                          const Divider(height: 1, color: _line),
                      itemBuilder: (context, index) {
                        final line = _logs[index];
                        final isError = line.contains('ERROR') ||
                            line.contains('RATE_LIMITED');
                        final isConnected = line.contains('CONNECTED');
                        return Padding(
                          padding: const EdgeInsets.symmetric(vertical: 10),
                          child: Row(
                              crossAxisAlignment: CrossAxisAlignment.start,
                              children: [
                                Icon(
                                    isError
                                        ? Icons.error_outline
                                        : (isConnected
                                            ? Icons.check_circle_outline
                                            : Icons.circle_outlined),
                                    size: 16,
                                    color: isError
                                        ? const Color(0xFFFF7185)
                                        : (isConnected ? _accent : _muted)),
                                const SizedBox(width: 10),
                                Expanded(
                                    child: SelectableText(line,
                                        style: TextStyle(
                                            fontFamily: 'monospace',
                                            fontSize: 11,
                                            height: 1.45,
                                            color: isError
                                                ? const Color(0xFFFFA0AB)
                                                : const Color(0xFFC6D0DD)))),
                              ]),
                        );
                      },
                    ),
            ),
          ),
        ]),
      );
}

class _Sidebar extends StatelessWidget {
  const _Sidebar({required this.active, required this.onSelect});
  final String active;
  final ValueChanged<String> onSelect;

  @override
  Widget build(BuildContext context) => Container(
        width: 236,
        decoration: const BoxDecoration(
            color: Color(0xFF0E1219),
            border: Border(right: BorderSide(color: _line))),
        padding: const EdgeInsets.fromLTRB(17, 22, 14, 18),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Row(children: [
            Container(
                width: 38,
                height: 38,
                decoration: BoxDecoration(
                    color: const Color(0xFF19332F),
                    borderRadius: BorderRadius.circular(12)),
                child: const Icon(Icons.graphic_eq_rounded, color: _accent)),
            const SizedBox(width: 11),
            const Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text('WHEREBY',
                      style: TextStyle(
                          fontWeight: FontWeight.w800,
                          letterSpacing: 1.1,
                          fontSize: 13)),
                  Text('BOT CONTROL',
                      style: TextStyle(
                          color: _muted, fontSize: 9, letterSpacing: 1.5))
                ]),
          ]),
          const SizedBox(height: 38),
          const Padding(
              padding: EdgeInsets.only(left: 12, bottom: 10),
              child: Text('РАБОЧЕЕ ПРОСТРАНСТВО',
                  style: TextStyle(
                      color: Color(0xFF667386),
                      fontSize: 9,
                      letterSpacing: 1.15,
                      fontWeight: FontWeight.w700))),
          _NavItem(
              icon: Icons.space_dashboard_outlined,
              label: 'Обзор',
              selected: active == 'Обзор',
              onTap: () => onSelect('Обзор')),
          _NavItem(
              icon: Icons.receipt_long_outlined,
              label: 'Журнал',
              selected: active == 'Журнал',
              onTap: () => onSelect('Журнал')),
          const Spacer(),
          Container(
            width: double.infinity,
            padding: const EdgeInsets.all(13),
            decoration: BoxDecoration(
                color: _panel,
                borderRadius: BorderRadius.circular(15),
                border: Border.all(color: _line)),
            child: const Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Icon(Icons.shield_outlined, color: _blue, size: 18),
                  SizedBox(height: 10),
                  Text('Локальный запуск',
                      style:
                          TextStyle(fontSize: 12, fontWeight: FontWeight.w600)),
                  SizedBox(height: 4),
                  Text('Управление остаётся на этом компьютере.',
                      style:
                          TextStyle(color: _muted, fontSize: 10, height: 1.4)),
                ]),
          ),
          const SizedBox(height: 13),
          const Padding(
              padding: EdgeInsets.only(left: 4),
              child: Text('WHEREBY BOTS  ·  0.1.0',
                  style: TextStyle(
                      color: Color(0xFF596577),
                      fontSize: 9,
                      letterSpacing: 0.6))),
        ]),
      );
}

class _TopBar extends StatelessWidget {
  const _TopBar({required this.status, required this.running});
  final String status;
  final bool running;

  @override
  Widget build(BuildContext context) => Container(
        height: 68,
        padding: const EdgeInsets.symmetric(horizontal: 34),
        decoration: const BoxDecoration(
            color: Color(0xE90B0E13),
            border: Border(bottom: BorderSide(color: _line))),
        child: Row(children: [
          const Icon(Icons.computer_outlined, color: _muted, size: 17),
          const SizedBox(width: 9),
          const Text('Рабочая станция',
              style: TextStyle(color: Color(0xFFC8D0DB), fontSize: 12)),
          const SizedBox(width: 8),
          const Icon(Icons.chevron_right_rounded,
              color: Color(0xFF536073), size: 17),
          const Text('Локальная сессия',
              style: TextStyle(color: _muted, fontSize: 12)),
          const Spacer(),
          Container(
              width: 7,
              height: 7,
              decoration: BoxDecoration(
                  color: running ? _accent : const Color(0xFF788497),
                  shape: BoxShape.circle,
                  boxShadow: running
                      ? [
                          BoxShadow(
                              color: _accent.withValues(alpha: .55), blurRadius: 9)
                        ]
                      : [])),
          const SizedBox(width: 9),
          Text(status,
              style: const TextStyle(color: Color(0xFFB7C1CF), fontSize: 12)),
          const SizedBox(width: 14),
          const CircleAvatar(
              radius: 16,
              backgroundColor: Color(0xFF243241),
              child: Icon(Icons.person_outline_rounded,
                  size: 17, color: Color(0xFFB9C9DB))),
        ]),
      );
}

class _PageHeading extends StatelessWidget {
  const _PageHeading(
      {required this.title, required this.subtitle, this.trailing});
  final String title;
  final String subtitle;
  final Widget? trailing;

  @override
  Widget build(BuildContext context) =>
      Row(crossAxisAlignment: CrossAxisAlignment.end, children: [
        Expanded(
            child:
                Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text(title, style: Theme.of(context).textTheme.headlineMedium),
          const SizedBox(height: 5),
          Text(subtitle, style: const TextStyle(color: _muted, fontSize: 13))
        ])),
        if (trailing != null) trailing!,
      ]);
}

class _StatsRow extends StatelessWidget {
  const _StatsRow(
      {required this.count,
      required this.profile,
      required this.elapsed,
      required this.running});
  final int count;
  final String profile;
  final String elapsed;
  final bool running;

  @override
  Widget build(BuildContext context) => Row(children: [
        Expanded(
            child: _StatCard(
                icon: Icons.groups_2_outlined,
                label: 'БОТЫ В СЕССИИ',
                value: '$count',
                detail: 'участников',
                tint: _blue)),
        const SizedBox(width: 12),
        Expanded(
            child: _StatCard(
                icon: Icons.bolt_rounded,
                label: 'ПРОФИЛЬ',
                value: profile.toUpperCase(),
                detail: profile == 'light' ? 'один Chrome' : 'отдельные окна',
                tint: _accent)),
        const SizedBox(width: 12),
        Expanded(
            child: _StatCard(
                icon: Icons.timer_outlined,
                label: 'ВРЕМЯ СЕССИИ',
                value: running ? elapsed : '—',
                detail: running ? 'текущий запуск' : 'ожидание запуска',
                tint: const Color(0xFFFFC078))),
      ]);
}

class _StatCard extends StatelessWidget {
  const _StatCard(
      {required this.icon,
      required this.label,
      required this.value,
      required this.detail,
      required this.tint});
  final IconData icon;
  final String label;
  final String value;
  final String detail;
  final Color tint;

  @override
  Widget build(BuildContext context) => Container(
        padding: const EdgeInsets.all(16),
        decoration: BoxDecoration(
            color: _panel,
            borderRadius: BorderRadius.circular(17),
            border: Border.all(color: _line)),
        child: Row(children: [
          Container(
              width: 39,
              height: 39,
              decoration: BoxDecoration(
                  color: tint.withValues(alpha: .10),
                  borderRadius: BorderRadius.circular(12)),
              child: Icon(icon, size: 19, color: tint)),
          const SizedBox(width: 12),
          Expanded(
              child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                Text(label,
                    style: const TextStyle(
                        color: _muted,
                        fontSize: 9,
                        letterSpacing: .7,
                        fontWeight: FontWeight.w700)),
                const SizedBox(height: 4),
                Row(crossAxisAlignment: CrossAxisAlignment.end, children: [
                  Text(value,
                      style: const TextStyle(
                          fontSize: 19,
                          fontWeight: FontWeight.w700,
                          letterSpacing: -.4)),
                  const SizedBox(width: 7),
                  Flexible(
                      child: Padding(
                          padding: const EdgeInsets.only(bottom: 2),
                          child: Text(detail,
                              overflow: TextOverflow.ellipsis,
                              style: const TextStyle(
                                  color: _muted, fontSize: 10))))
                ])
              ])),
        ]),
      );
}

class _Card extends StatelessWidget {
  const _Card({required this.child});
  final Widget child;
  @override
  Widget build(BuildContext context) => Container(
      width: double.infinity,
      padding: const EdgeInsets.all(20),
      decoration: BoxDecoration(
          color: _panel,
          borderRadius: BorderRadius.circular(20),
          border: Border.all(color: _line)),
      child: child);
}

class _SectionHeader extends StatelessWidget {
  const _SectionHeader(
      {required this.icon, required this.title, required this.subtitle});
  final IconData icon;
  final String title;
  final String subtitle;
  @override
  Widget build(BuildContext context) => Row(children: [
        Container(
            width: 35,
            height: 35,
            decoration: BoxDecoration(
                color: const Color(0xFF1B2932),
                borderRadius: BorderRadius.circular(11)),
            child: Icon(icon, size: 18, color: _accent)),
        const SizedBox(width: 11),
        Expanded(
            child:
                Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text(title, style: Theme.of(context).textTheme.titleMedium),
          const SizedBox(height: 2),
          Text(subtitle, style: const TextStyle(color: _muted, fontSize: 11))
        ])),
      ]);
}

class _FieldLabel extends StatelessWidget {
  const _FieldLabel({required this.label});
  final String label;
  @override
  Widget build(BuildContext context) => Text(label,
      style: const TextStyle(
          color: Color(0xFF98A5B6),
          fontWeight: FontWeight.w700,
          fontSize: 9,
          letterSpacing: .9));
}

class _ProfileToggle extends StatelessWidget {
  const _ProfileToggle(
      {required this.value, required this.enabled, required this.onChanged});
  final String value;
  final bool enabled;
  final ValueChanged<String> onChanged;
  @override
  Widget build(BuildContext context) => Container(
        padding: const EdgeInsets.all(3),
        decoration: BoxDecoration(
            color: const Color(0xFF0D1219),
            borderRadius: BorderRadius.circular(11),
            border: Border.all(color: _line)),
        child: Row(mainAxisSize: MainAxisSize.min, children: [
          _ProfileChoice(
              label: 'Standard',
              selected: value == 'standard',
              enabled: enabled,
              onTap: () => onChanged('standard')),
          _ProfileChoice(
              label: 'Light',
              selected: value == 'light',
              enabled: enabled,
              onTap: () => onChanged('light')),
        ]),
      );
}

class _ProfileChoice extends StatelessWidget {
  const _ProfileChoice(
      {required this.label,
      required this.selected,
      required this.enabled,
      required this.onTap});
  final String label;
  final bool selected;
  final bool enabled;
  final VoidCallback onTap;
  @override
  Widget build(BuildContext context) => InkWell(
        borderRadius: BorderRadius.circular(8),
        onTap: enabled ? onTap : null,
        child: AnimatedContainer(
            duration: const Duration(milliseconds: 160),
            padding: const EdgeInsets.symmetric(horizontal: 13, vertical: 8),
            decoration: BoxDecoration(
                color: selected ? const Color(0xFF20352F) : Colors.transparent,
                borderRadius: BorderRadius.circular(8)),
            child: Text(label,
                style: TextStyle(
                    color: selected ? _accent : _muted,
                    fontSize: 11,
                    fontWeight: FontWeight.w700))),
      );
}

class _NumberControl extends StatelessWidget {
  const _NumberControl(
      {required this.label,
      required this.value,
      required this.min,
      required this.max,
      required this.enabled,
      required this.onChanged,
      this.suffix = ''});
  final String label;
  final int value;
  final int min;
  final int max;
  final bool enabled;
  final String suffix;
  final ValueChanged<int> onChanged;
  @override
  Widget build(BuildContext context) => Container(
        padding: const EdgeInsets.fromLTRB(12, 9, 8, 8),
        decoration: BoxDecoration(
            color: const Color(0xFF0E131B),
            borderRadius: BorderRadius.circular(13),
            border: Border.all(color: _line)),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text(label, style: const TextStyle(color: _muted, fontSize: 10)),
          Row(children: [
            Expanded(
                child: SliderTheme(
                    data: SliderTheme.of(context).copyWith(
                        trackHeight: 2,
                        thumbShape:
                            const RoundSliderThumbShape(enabledThumbRadius: 6),
                        overlayShape:
                            const RoundSliderOverlayShape(overlayRadius: 12)),
                    child: Slider(
                        value: value
                            .toDouble()
                            .clamp(min.toDouble(), max.toDouble())
                            .toDouble(),
                        min: min.toDouble(),
                        max: max.toDouble(),
                        divisions: max - min,
                        onChanged:
                            enabled ? (v) => onChanged(v.round()) : null))),
            Text('$value$suffix',
                style: const TextStyle(
                    color: Color(0xFFE1E7EF),
                    fontSize: 12,
                    fontWeight: FontWeight.w700)),
          ]),
        ]),
      );
}

class _SwitchRow extends StatelessWidget {
  const _SwitchRow(
      {required this.title,
      required this.subtitle,
      required this.value,
      required this.enabled,
      required this.onChanged});
  final String title;
  final String subtitle;
  final bool value;
  final bool enabled;
  final ValueChanged<bool> onChanged;
  @override
  Widget build(BuildContext context) => Row(children: [
        Expanded(
            child:
                Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text(title,
              style:
                  const TextStyle(fontSize: 12, fontWeight: FontWeight.w600)),
          const SizedBox(height: 2),
          Text(subtitle, style: const TextStyle(color: _muted, fontSize: 10))
        ])),
        Switch(value: value, onChanged: enabled ? onChanged : null),
      ]);
}

class _GreenPreview extends StatelessWidget {
  const _GreenPreview();
  @override
  Widget build(BuildContext context) => Container(
        height: 112,
        decoration: BoxDecoration(
            color: const Color(0xFF07100D),
            borderRadius: BorderRadius.circular(14),
            border: Border.all(color: _line)),
        child: Row(children: [
          const SizedBox(width: 13),
          Container(
              width: 84,
              height: 76,
              decoration: BoxDecoration(
                  color: const Color(0xFF00D36F),
                  borderRadius: BorderRadius.circular(10),
                  boxShadow: [
                    BoxShadow(
                        color: const Color(0xFF00D36F).withValues(alpha: .14),
                        blurRadius: 24)
                  ]),
              child: const Center(
                  child: Icon(Icons.videocam_rounded,
                      color: Color(0xFF06321C), size: 28))),
          const SizedBox(width: 14),
          const Expanded(
              child: Column(
                  mainAxisAlignment: MainAxisAlignment.center,
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                Text('Тестовая камера',
                    style:
                        TextStyle(fontWeight: FontWeight.w700, fontSize: 12)),
                SizedBox(height: 5),
                Text('Зелёный кадр · 160 × 120 · 1 FPS',
                    style: TextStyle(color: _muted, fontSize: 10)),
                SizedBox(height: 7),
                Text('Готово к проверке камеры',
                    style: TextStyle(
                        color: _accent,
                        fontSize: 10,
                        fontWeight: FontWeight.w600))
              ])),
          const SizedBox(width: 10),
        ]),
      );
}

class _EmptyOverrides extends StatelessWidget {
  const _EmptyOverrides();
  @override
  Widget build(BuildContext context) => Container(
      padding: const EdgeInsets.all(14),
      decoration: BoxDecoration(
          color: const Color(0xFF0E131B),
          borderRadius: BorderRadius.circular(13),
          border: Border.all(color: _line)),
      child: const Row(children: [
        Icon(Icons.info_outline_rounded, size: 17, color: _blue),
        SizedBox(width: 9),
        Expanded(
            child: Text(
                'Все боты используют настройки выше. Добавь override для другого канала или ролика.',
                style: TextStyle(color: _muted, fontSize: 11, height: 1.4)))
      ]));
}

class _OverrideEditor extends StatelessWidget {
  const _OverrideEditor(
      {required this.draft,
      required this.enabled,
      required this.onPickMedia,
      required this.onPickAudio,
      required this.onRemove});
  final BotOverrideDraft draft;
  final bool enabled;
  final VoidCallback onPickMedia;
  final VoidCallback onPickAudio;
  final VoidCallback onRemove;
  @override
  Widget build(BuildContext context) => Container(
        padding: const EdgeInsets.all(13),
        decoration: BoxDecoration(
            color: const Color(0xFF0E131B),
            borderRadius: BorderRadius.circular(14),
            border: Border.all(color: _line)),
        child: Column(children: [
          Row(children: [
            Container(
                width: 25,
                height: 25,
                decoration: BoxDecoration(
                    color: const Color(0xFF1B2932),
                    borderRadius: BorderRadius.circular(8)),
                child: Center(
                    child: Text('${draft.index}',
                        style: const TextStyle(
                            color: _blue,
                            fontSize: 11,
                            fontWeight: FontWeight.w700)))),
            const SizedBox(width: 9),
            const Expanded(
                child: Text('Индивидуальные настройки',
                    style:
                        TextStyle(fontSize: 11, fontWeight: FontWeight.w600))),
            IconButton(
                tooltip: 'Удалить override',
                onPressed: enabled ? onRemove : null,
                icon: const Icon(Icons.delete_outline_rounded,
                    size: 18, color: _muted))
          ]),
          const SizedBox(height: 7),
          TextField(
              controller: draft.nickname,
              enabled: enabled,
              decoration:
                  const InputDecoration(labelText: 'Имя бота', isDense: true)),
          const SizedBox(height: 8),
          TextField(
              controller: draft.room,
              enabled: enabled,
              decoration: const InputDecoration(
                  labelText: 'Другая комната (необязательно)', isDense: true)),
          const SizedBox(height: 8),
          Row(children: [
            Expanded(
                child: TextField(
                    controller: draft.media,
                    enabled: enabled,
                    decoration: const InputDecoration(
                        labelText: 'Свой медиафайл (необязательно)',
                        isDense: true))),
            const SizedBox(width: 6),
            IconButton(
                tooltip: 'Выбрать медиа',
                onPressed: enabled ? onPickMedia : null,
                icon: const Icon(Icons.folder_open_outlined, color: _blue))
          ]),
          const SizedBox(height: 7),
          Row(children: [
            Expanded(
                child: TextField(
                    controller: draft.audio,
                    enabled: enabled,
                    decoration: const InputDecoration(
                        labelText: 'Отдельное аудио (необязательно)',
                        isDense: true))),
            const SizedBox(width: 6),
            IconButton(
                tooltip: 'Выбрать аудио',
                onPressed: enabled ? onPickAudio : null,
                icon: const Icon(Icons.graphic_eq_rounded, color: _blue))
          ]),
        ]),
      );
}

class _NavItem extends StatelessWidget {
  const _NavItem(
      {required this.icon,
      required this.label,
      required this.selected,
      required this.onTap});
  final IconData icon;
  final String label;
  final bool selected;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) => Padding(
        padding: const EdgeInsets.only(bottom: 4),
        child: Material(
          color: selected ? const Color(0xFF1A2B2A) : Colors.transparent,
          borderRadius: BorderRadius.circular(11),
          child: InkWell(
            borderRadius: BorderRadius.circular(11),
            onTap: onTap,
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 11),
              child: Row(children: [
                Icon(icon, size: 18, color: selected ? _accent : _muted),
                const SizedBox(width: 11),
                Text(label,
                    style: TextStyle(
                        color: selected
                            ? const Color(0xFFE6F4EF)
                            : const Color(0xFFA8B2C0),
                        fontSize: 12,
                        fontWeight:
                            selected ? FontWeight.w600 : FontWeight.w500)),
                if (selected) ...[
                  const Spacer(),
                  Container(
                      width: 5,
                      height: 5,
                      decoration: const BoxDecoration(
                          color: _accent, shape: BoxShape.circle)),
                ],
              ]),
            ),
          ),
        ),
      );
}

class _StatusPill extends StatelessWidget {
  const _StatusPill({required this.label, required this.active});
  final String label;
  final bool active;
  @override
  Widget build(BuildContext context) => Container(
      padding: const EdgeInsets.symmetric(horizontal: 11, vertical: 7),
      decoration: BoxDecoration(
          color: active ? const Color(0xFF142A25) : const Color(0xFF171E29),
          borderRadius: BorderRadius.circular(30),
          border: Border.all(color: active ? const Color(0xFF28544A) : _line)),
      child: Row(mainAxisSize: MainAxisSize.min, children: [
        Container(
            width: 6,
            height: 6,
            decoration: BoxDecoration(
                color: active ? _accent : _muted, shape: BoxShape.circle)),
        const SizedBox(width: 7),
        Text(label,
            style: TextStyle(
                color: active ? _accent : const Color(0xFFACB7C6),
                fontSize: 9,
                letterSpacing: .6,
                fontWeight: FontWeight.w700))
      ]));
}

class _ErrorBanner extends StatelessWidget {
  const _ErrorBanner({required this.message});
  final String message;
  @override
  Widget build(BuildContext context) => Container(
      padding: const EdgeInsets.all(13),
      decoration: BoxDecoration(
          color: const Color(0xFF321B22),
          borderRadius: BorderRadius.circular(13),
          border: Border.all(color: const Color(0xFF6D303C))),
      child: Row(children: [
        const Icon(Icons.warning_amber_rounded,
            size: 18, color: Color(0xFFFF8796)),
        const SizedBox(width: 10),
        Expanded(
            child: Text(message,
                style: const TextStyle(color: Color(0xFFFFB1BA), fontSize: 12)))
      ]));
}
