// One observation and at most one action. No network or browser storage access.
(name, phase, done, media, lowData) => {
  const state = state => ({state});
  const visible = el => el.getClientRects().length && getComputedStyle(el).visibility !== 'hidden';
  const enabled = el => visible(el) && !el.disabled && el.getAttribute('aria-disabled') !== 'true';
  const labels = new Map();
  const label = e => {
    if (!labels.has(e)) labels.set(e, (e.getAttribute('aria-label') || e.textContent || e.value || e.title || '').trim());
    return labels.get(e);
  };
  const buttons = [...document.querySelectorAll('button,[role="button"],input[type="submit"]')];
  const button = re => buttons.find(e => re.test(label(e)) && enabled(e));
  const leave = button(/^leave( room| meeting)?$/i);
  const tiles = phase !== 'leave' && leave ? [...document.querySelectorAll('[data-clientid]')] : [];
  const inside = phase !== 'leave' && !!leave && (!!button(/^people(\s*\d+)?$/i) || tiles.some(visible));
  const click = (button, key) => {
    if (done[key]) return state('WAIT');
    button.scrollIntoView({block: 'nearest', inline: 'nearest'});
    const rect = button.getBoundingClientRect();
    const x = (Math.max(0, rect.left) + Math.min(innerWidth, rect.right)) / 2;
    const y = (Math.max(0, rect.top) + Math.min(innerHeight, rect.bottom)) / 2;
    if (!button.contains(document.elementFromPoint(x, y))) return {...state('WAIT'), blocked: label(button).slice(0, 60)};
    return {state: key, click: {x, y}};
  };
  const terminalHint = /left|removed|kicked|denied|full|exist|allowed|wrap|rate limit|throttle/i;
  const terminalState = text => {
    if (!text || !terminalHint.test(text)) return;
    if (/rate limit active for throttle key/i.test(text)) return 'RATE_LIMITED';
    if (/you(?:[’']ve| have)? left the (room|meeting|call)|that.s a wrap/i.test(text)) return 'LEFT';
    if (/you(?:[’']ve been| have been| were) (removed|kicked)\b/i.test(text)) return 'KICKED';
    if (/request was denied|denied your request|room is full|room does not exist|not allowed to join/i.test(text)) return 'DENIED';
  };
  const body = document.body;
  const rawText = body?.textContent;
  const text = phase === 'stay' && inside && rawText && !terminalState(rawText) ? '' : body?.innerText || '';
  const terminal = terminalState(text);
  if (terminal) return state(terminal);
  if (phase === 'leave') {
    const confirm = [...document.querySelectorAll('[role="dialog"] button,[role="menu"] button,[role="menuitem"]')]
      .find(e => enabled(e) && /^leave( room| meeting| for me)?$/i.test(label(e)));
    if (done.LEAVE && confirm) return click(confirm, 'CONFIRM');
    if (leave) return click(leave, 'LEAVE');
    return state('WAIT');
  }
  if (inside) {
    const self = tiles.find(e => /\(you\)/i.test(e.textContent ?? e.innerText) && visible(e) && /\(you\)/i.test(e.innerText));
    if (self && !self.innerText.includes(name)) return state('WRONG_NAME');
    if (lowData && phase === 'stay' && !done.LOW_DATA_ENABLED) {
      const option = [...document.querySelectorAll('label')].find(e => visible(e) && /^low data mode\b/i.test(label(e)));
      const toggle = option?.control || option?.querySelector('input[type="checkbox"],[role="switch"]');
      const checked = toggle?.checked ?? toggle?.getAttribute('aria-checked');
      if (checked === true || checked === 'true') {
        const close = button(/^close( settings)?$/i);
        if (!close) return state('LOW_DATA_ENABLED');
        const action = click(close, 'LOW_DATA_ENABLED');
        return action.click ? action : state('CONNECTED');
      }
      const advanced = button(/^advanced$/i);
      const settings = button(/^settings$/i);
      const control = option && (checked === false || checked === 'false') ? [option, 'LOW_DATA_TOGGLE'] :
        advanced ? [advanced, 'LOW_DATA_ADVANCED'] : [settings, 'LOW_DATA_SETTINGS'];
      if (control[0]) {
        const action = click(...control);
        if (action.click) return action;
      }
    }
    if (media && phase === 'stay') {
      const microphone = button(/^(unmute( microphone| mic)?|turn (on (the )?(microphone|mic)|(microphone|mic) on)|enable (microphone|mic))(\s*\(.*\))?$/i);
      const camera = button(/^(turn (on (the )?(camera|video)|(camera|video) on)|enable (camera|video)|start (camera|video))(\s*\(.*\))?$/i);
      for (const [control, key] of [[microphone, 'MIC_ON'], [camera, 'CAMERA_ON']]) {
        if (!control || done[key]) continue;
        const action = click(control, key);
        if (action.click) return action;
      }
    }
    return state('CONNECTED');
  }
  if (phase === 'stay') return state('LOST');
  const knock = button(/^knock( to enter| again)?$/i);
  const knockInfo = () => {
    const matches = buttons.filter(e => /knock/i.test(label(e)));
    const reason = matches.some(enabled) ? 'ready' :
      matches.length ? (matches.some(visible) ? 'disabled' : 'hidden') : 'absent';
    return {reason, labels: matches.slice(0, 3).map(e => label(e).slice(0, 60))};
  };
  if (/please wait to be let in|host has been notified/i.test(text)) {
    if (knock && !done.KNOCK) return click(knock, 'KNOCK');
    return done.KNOCK ? state('WAITING_APPROVAL') : {...state('WAITING_APPROVAL'), knock: knockInfo()};
  }
  const input = [...document.querySelectorAll('input')].find(e =>
    visible(e) && ['text',''].includes(e.type) && !e.disabled &&
    /name/i.test([e.name,e.placeholder,e.getAttribute('aria-label'),e.labels?.[0]?.innerText].join(' ')));
  if (input && input.value !== name) {
    if (done.NAME) return state('WAIT');
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(input,name);
    input.dispatchEvent(new Event('input',{bubbles:true}));
    input.dispatchEvent(new Event('change',{bubbles:true}));
    return state('NAME');
  }
  const request = button(/^request permissions$/i);
  if (request && !done.REQUEST_MEDIA) return click(request, 'REQUEST_MEDIA');
  const next = button(/^continue without (cam(era)? and mic(rophone)?|devices)$/i);
  if (next && !media) return click(next, 'NO_MEDIA');
  if (input) {
    const save = button(/^(continue|save|set name|ok)$/i);
    if (save) return click(save, 'SAVE');
  }
  if (knock) return click(knock, 'KNOCK');
  const join = button(/^join( now| room| meeting| the meeting)?$/i);
  if (join) return click(join, 'JOIN');
  return state('WAIT');
}
