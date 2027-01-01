# Установка Linux bundle

Архив содержит Go-бинарник, закреплённый Chrome for Testing и Flutter UI. Flutter SDK для запуска установленного bundle не нужен.

## Требования

Ubuntu 24.04 x86-64 с графической сессией и библиотеками Flutter/Chrome:

```sh
sudo apt-get install libgtk-3-0t64 libglib2.0-0t64 libnss3 libnspr4 libgbm1 libasound2t64 \
  libatk1.0-0t64 libatk-bridge2.0-0t64 libcups2t64 libdrm2 libx11-6 libxcomposite1 \
  libxdamage1 libxext6 libxfixes3 libxrandr2 libxkbcommon0 libxss1 libxtst6 \
  libcairo2 libpango-1.0-0 libpangocairo-1.0-0
```

## Запуск

Распакуйте архив в постоянный каталог и запустите UI:

```sh
tar -xzf whereby-bots-linux-amd64-VERSION.tar.gz
cd whereby-bots-linux-amd64-VERSION
./ui/whereby_bots_ui
```

UI сохраняет конфиг и журнал в `${XDG_CONFIG_HOME:-$HOME/.config}/whereby-bots/`. Медиафайлы остаются по указанным в конфиге путям; архив не содержит `video-examples/`.

Для обновления скачайте и распакуйте новый архив в новый каталог. Пользовательский конфиг и журнал останутся в каталоге конфигурации. Старую распакованную версию можно удалить после проверки новой.

Версию бинарника можно проверить командой `./bot -version`. `BUILD-INFO` содержит версию bundle и короткий Git commit.
