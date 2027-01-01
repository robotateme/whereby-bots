const assert = require('node:assert/strict');
const vm = require('node:vm');
const source = require('node:fs').readFileSync('dom.js', 'utf8');

let buttons = [];
let tiles = [];
let inputs = [];
let labels = [];
let pointerTarget;
class Input {
  set value(name) { this.nameValue = name; }
  get value() { return this.nameValue; }
  dispatchEvent() {}
}
const el = innerText => ({
  innerText,
  textContent: innerText,
  getClientRects: () => [1],
  getAttribute: () => null,
  getBoundingClientRect: () => ({left: 0, right: 20, top: 0, bottom: 20}),
  scrollIntoView() { pointerTarget = this; },
  contains(target) { return this === target; },
});
const document = {
  body: {innerText: ''},
  elementFromPoint: () => pointerTarget,
  querySelectorAll: selector => {
    if (selector.startsWith('button')) return buttons;
    if (selector === '[data-clientid]') return tiles;
    if (selector === 'input') return inputs;
    if (selector === 'label') return labels;
    return [];
  },
};
const step = vm.runInNewContext(source, {
  document, HTMLInputElement: Input, Event,
  getComputedStyle: () => ({visibility: 'visible'}),
  innerWidth: 100, innerHeight: 100,
});
const check = (expected, phase = 'join', done = {}, media = false, lowData = false) => {
  const result = step('Astra', phase, done, media, lowData);
  assert.equal(result.state, expected);
  return result;
};

inputs = [Object.assign(new Input(), el(''), {type: 'text', placeholder: 'Your name'})];
check('NAME');
assert.equal(inputs[0].value, 'Astra');
inputs = [];
buttons = [el('Request permissions')];
check('REQUEST_MEDIA');
check('WAIT', 'join', {REQUEST_MEDIA: true});
buttons = [el('Continue without devices')];
check('NO_MEDIA');
check('WAIT', 'join', {}, true);
buttons = [el('Knock')];
assert.equal(check('KNOCK').click.x, 10);
assert.equal(check('WAIT', 'join', {KNOCK: true}).click, undefined);
document.body.innerText = 'Please wait to be let in...';
buttons = [];
const absent = check('WAITING_APPROVAL', 'join', {KNOCK: false}).knock;
assert.equal(absent.reason, 'absent');
assert.equal(absent.labels.length, 0);
buttons = [el('Knock again')];
check('WAITING_APPROVAL', 'join', {KNOCK: true});
buttons = [Object.assign(el('Knock again'), {disabled: true})];
const disabled = check('WAITING_APPROVAL', 'join', {KNOCK: false}).knock;
assert.equal(disabled.reason, 'disabled');
assert.equal(disabled.labels[0], 'Knock again');
buttons = [el('Knock again')];
check('KNOCK', 'join', {KNOCK: false});
document.body.innerText = '';
buttons = [el('Join meeting')];
check('JOIN');
buttons = [el('Leave'), el('People')];
tiles = [el('Astra (you)')];
check('CONNECTED');
check('CONNECTED', 'stay');
buttons.push(el('Settings'));
check('LOW_DATA_SETTINGS', 'stay', {}, true, true);
buttons.push(el('Advanced'));
check('LOW_DATA_ADVANCED', 'stay', {LOW_DATA_SETTINGS: true}, true, true);
const lowDataControl = {checked: false};
labels = [Object.assign(el('Low data mode'), {control: lowDataControl})];
check('LOW_DATA_TOGGLE', 'stay', {LOW_DATA_SETTINGS: true, LOW_DATA_ADVANCED: true}, true, true);
lowDataControl.checked = true;
buttons.push(el('Close'));
assert.ok(check('LOW_DATA_ENABLED', 'stay', {LOW_DATA_TOGGLE: true}, true, true).click);
check('CONNECTED', 'stay', {LOW_DATA_ENABLED: true}, true, true);
buttons.push(el('Unmute microphone'), el('Turn on camera'));
check('MIC_ON', 'stay', {}, true);
check('CAMERA_ON', 'stay', {MIC_ON: true}, true);
document.body.innerText = 'You’ve been removed from the room';
document.body.textContent = document.body.innerText;
check('KICKED', 'stay');
document.body.innerText = '';
check('CONNECTED', 'stay');
delete document.body.textContent;
document.body.innerText = 'Your request was denied';
check('DENIED', 'join');
document.body.innerText = '';
tiles = [el('Other (you)')];
check('WRONG_NAME');
check('LEAVE', 'leave');
document.body.innerText = 'You left the meeting';
check('LEFT', 'leave');
console.log('DOM fixtures passed');
