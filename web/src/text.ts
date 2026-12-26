// Every word of the console in both languages. The Korean object has to have the
// shape of the English one, so a missing or outdated translation does not compile.
// What a run found is worded by the engine and shown as it comes.

import { createContext, useContext } from 'react'
import type { Cause, Fix, Lang, Load, Outcome, Phase, State, TargetCheck } from './api'
import { comma, millis, rate } from './format'

const s = (n: number, one: string, many = one + 's') => `${comma(n)} ${Math.round(n) === 1 ? one : many}`
const and = (names: string[]) => [names.slice(0, -1).join(', '), ...names.slice(-1)].filter(Boolean).join(' and ')

/** What the engine withholds when every visitor had a login of their own. */
const LOGIN = 'login'

const en = {
  // --- frame
  tagline: 'what breaks first?',
  pastRuns: 'Past runs',
  otherLanguage: '한국어',
  engineGone: 'Lost contact with tmula. Check that it is still running in your terminal.',
  reconnect: 'Try again',
  loading: 'Loading…',
  failed: (detail: string) => `That did not work: ${detail}`,
  brokeOff: 'The connection broke off. Try again.',
  notFromTmula: (status: number) => `The answer (${status}) did not come from tmula. Is there a proxy in between?`,
  crashed: 'This page could not be shown',
  crashedWhy: 'The fault is in tmula. Your runs and their results are still there.',

  // --- start
  startTitle: 'Give it your access log. It tells you what breaks first when people pile in.',
  startLead:
    'It learns the paths people really took and sends virtual visitors down the same paths, more and more of them. Then it tells you whether the load broke a step, or a bug that was there all along.',
  drop: 'Drop an access log here, or click to choose one',
  dropFormats: 'nginx, Apache, JSON and most other formats, .gz too. An OpenAPI document or a HAR recording also works.',
  staysHere: 'The file stays on this computer.',
  goesTo: (host: string) => `The file goes to the tmula on ${host}.`,
  paste: 'Paste log lines instead',
  pasteLabel: 'Log lines',
  pasteGo: 'Read these lines',
  pastedName: 'pasted log',
  demo: 'Try it on a sample shop',
  demoWhy: 'No log at hand? A small shop with planted faults starts on this computer, together with its log.',
  demoName: 'sample shop',
  demoStarting: 'Starting the sample shop…',
  demoFailed: 'The sample shop did not start.',
  reading: (name: string) => `Reading ${name}…`,
  noJourney: (name: string) => `Found no journey in ${name}.`,
  unreadableFile: 'The browser could not read the file. It may have been moved, or it is a folder.',
  recent: 'Recent runs',
  seeAll: 'See all',

  // --- review
  reviewTitle: (n: number) => `Your visitors take ${s(n, 'step')}`,
  learnedFrom: (visits: number, requests: number) => `Learned from ${s(visits, 'visit')} and ${s(requests, 'request')}.`,
  nothingSent: 'Nothing has been sent yet.',
  leftOut: 'Left out',
  leftAssets: (n: number) => s(n, 'image or script', 'images and scripts'),
  leftChecks: (n: number) => s(n, 'health check'),
  leftBots: (n: number) => `${s(n, 'request')} from bots`,
  leftNeverWorked: (n: number) => `${s(n, 'request')} that never worked`,
  leftDeletes: (n: number, at: string[]) => `${s(n, 'request')} to delete something${at.length > 0 ? ` (${at.slice(0, 3).join(', ')}${at.length > 3 ? ` and ${at.length - 3} more` : ''})` : ''}`,
  leftSites: (n: number) => s(n, 'request to another site', 'requests to other sites'),
  leftUnreadable: (n: number) => s(n, 'unreadable line'),
  leftOther: (n: number) => s(n, 'technical request'),
  leftRare: (n: number) => s(n, 'rarely used address', 'rarely used addresses'),
  failedBefore: 'Already failing while the log was written',
  failedOf: (failed: number, total: number, status: number) => `${status} in ${comma(failed)} of ${comma(total)}`,
  unreadableLines: 'Lines that could not be read',
  fewVisits: (n: number) => `Only ${s(n, 'visit')}, so the real paths may differ. A full day of logs works better.`,
  oneClient:
    'Every request comes from the same address, so the visitors could not be told apart: the mix of requests is right, their order is a guess. Logging X-Forwarded-For fixes that.',
  botsKept: 'Nearly everything in this log was sent by scripts, so this is their journey.',
  truncated: 'The log is too long to be read to its end.',
  tailOnly: (mb: number) => `The file is large, so only its last ${mb} MB were read.`,
  severalSites: ([first, ...others]: string[]) =>
    `This file has requests to ${others.length + 1} sites, and this is the journey on ${first}. Left out: ${others.slice(0, 3).join(', ')}${others.length > 3 ? ` and ${others.length - 3} more` : ''}. In a terminal, --site picks another one.`,
  madeUp: (who: string[]) => `The log names real people, and a test must not ask for them. It asks for ${who.join(' and ')} instead.`,
  entry: 'Visitors come in',
  colStep: 'Step',
  colReach: 'Visitors who get here',
  again: (share: string) => `${share} do it again right away`,
  inputs: (n: number) => `${s(n, 'address', 'addresses')} from your log, mixed as they were`,
  leaveOut: 'Leave out',
  putBack: 'Put back',
  edit: 'Edit',
  done: 'Done',
  address: 'Address',
  body: 'Request body',
  noBody: 'has no request body yet',
  eachOwn: 'Write {{.visitor}} where every visitor needs a value of their own, like kim-{{.visitor}}@example.com.',
  deletes: 'deletes something',
  hasGap: (gap: string) => `needs a value for ${gap}`,

  blanksTitle: (n: number) => (n === 1 ? 'One step has no request body yet' : `${n} steps have no request body yet`),
  blanksNone: 'Does the server want a login?',
  blanksAgain: 'Paste the request again',
  blanksMore: 'Paste another request',
  blanksWhy: 'What people send is in no log and in no API description. You can take it from your browser.',
  blanksHow: 'Open the developer tools, go to Network, right-click the request, choose “Copy as cURL”, and paste it here. Several at once are fine.',
  blanksLogin: 'Paste a request you made while logged in, and its cookie or token goes with every step.',
  blanksOptional: 'You can also start without. If the server refuses, you will see what it said.',
  curlLabel: 'Requests copied as cURL',
  filled: (steps: string) => `Filled in: ${steps}.`,
  filledLogin: (headers: string) => `Login taken over (${headers}). It goes with every step and is never written to disk.`,
  keptAddresses: (steps: string) => `Visitors ask for many addresses here, so the pasted one is not used: ${steps}. To send all of them there, edit the step and write it down.`,
  unmatched: (requests: string) => `No step of this journey is like it: ${requests}.`,
  withheld: (names: string[]) => {
    const others = names.filter((n) => n !== LOGIN)
    return [
      ...(names.length > others.length ? ['How the visitors of this run logged in is never stored. Start it again in the terminal, or paste a request you made while logged in: then all of them share that login.'] : []),
      ...(others.length > 0 ? [`What may be a secret is never stored, so ${and(others)} ${others.length === 1 ? 'is' : 'are'} missing now. Paste the request again before you start.`] : []),
    ].join(' ')
  },
  forgotten: 'What you typed or pasted into a step is never stored, so it is gone after the reload. Please enter it again.',
  recordedLogin: (names: string) => `The recording holds a login (${names}). The visitors use it, and it is never written to disk.`,

  where: 'Where should the visitors go?',
  whereHint: 'The server you want to test, not the one your customers use.',
  checking: 'Checking…',
  answered: (request: string, status: number, ms: number) => `It answers: ${request} gave ${status} in ${millis(ms, 'en')}.`,
  answered404: (request: string) => `It answers, but there is no ${request} (404). Is this the service the log came from?`,
  answeredLogin: (request: string, status: number) => `It answers, but ${request} wants a login (${status}). Paste a request you made while logged in.`,
  answeredLoggedIn: (request: string, status: number) => `It answers. ${request} wants a login (${status}), and yours goes along when you start.`,
  answered5xx: (request: string, status: number) => `It answers, but ${request} fails right away (${status}).`,
  problem: (p: NonNullable<TargetCheck['problem']>) =>
    ({
      invalid: 'That is not an address. It should look like http://localhost:3000.',
      refused: 'Nothing is listening there. Is the server running, and is the port right?',
      'not-found': 'There is no server with that name.',
      timeout: 'No answer within 5 seconds.',
      tls: 'The secure connection failed: this computer does not trust the certificate, or the port does not speak HTTPS.',
      other: 'Something is there, but it does not answer in HTTP. Is the port right?',
    })[p],
  useInstead: (url: string) => `Use ${url} instead`,
  trustCertificate: 'Trust its certificate anyway (self-signed)',
  realQuestion: (host: string) => `Do real customers use ${host}?`,
  realNo: 'No, it is for testing',
  realYes: 'Yes',
  realWarn: 'They will feel the load, and real orders or accounts may be created.',
  skipWrites: (n: number) => (n === 1 ? 'Leave out the step that changes data' : `Leave out the ${n} steps that change data`),

  push: 'How hard should we push?',
  pushUsual: 'Like your busiest minute',
  pushTimes: (n: number) => `${n} times that`,
  pushPlain: (rps: number) => `${rate(rps)} requests/s`,
  pushOwn: 'Something else',
  pushUnit: 'requests/s',
  people: (n: number) => `about ${s(n, 'person', 'people')} at once`,
  promise: (host: string, rps: number, minutes: number) =>
    `Takes about ${minutes === 1 ? 'a minute' : `${minutes} minutes`}. Visitors go to ${host} one at a time first, then more and more until ${rate(rps)} requests/s.`,
  go: 'Start',
  goNeedsTarget: 'Add an address to start.',
  goNeedsAnswer: 'Answer the question above to start.',
  goNeedsRate: 'Add the requests/s to start.',
  goNeedsStep: 'Every step is left out. Put one back to start.',
  goAnyway: 'Load the live service',
  starting: 'Starting…',
  stillGoing: 'A run against this server is still going. Two at a time would only measure each other.',
  watchIt: 'Watch it',
  stopAndStart: 'Stop it and start',

  // --- running
  phaseTitle: (p: Phase) =>
    ({
      alone: 'First, one visitor at a time',
      crowd: 'Now more and more visitors. Nothing has broken yet.',
      hold: 'This is the most we send. Seeing whether it keeps up.',
      recover: 'The load is off. Waiting for the server to recover.',
      replay: 'Trying the visits that failed again, alone: load or bug?',
      cleanup: 'Deleting the test accounts',
      done: 'Putting the answer together',
    })[p],
  breaking: (step: string, rps: number) => `${step} gave way at about ${rate(rps)} requests/s`,
  liveNow: (rps: number) => `${rate(rps)} requests/s right now`,
  livePeople: (n: number) => `, like ${s(n, 'person', 'people')} on the site at once`,
  sent: (n: number) => `${s(n, 'request')} sent`,
  secondsLeft: (n: number) => `${n} s to go`,
  lastVisits: 'Waiting for the last visits to end',
  asking: (step: string, tries: number) => `${step}: try ${tries}`,
  deleted: (n: number, all: number) => `${comma(n)} of ${s(all, 'account')} deleted`,
  stop: 'Stop',
  stopping: 'Stopping…',

  // --- result
  /** fix: the server turns the step down, which is no bug. */
  plate: (outcome: Outcome, cause?: Cause, fix?: Fix) =>
    outcome === 'bug' && fix
      ? 'The server refused it'
      : outcome === 'broke' || outcome === 'bug'
      ? { load: 'The load', bug: 'A bug, not the load', both: 'A bug, and the load', lasting: 'It did not recover', unclear: 'Load or bug? Not clear yet' }[cause ?? 'unclear']
      : { held: 'Nothing broke', blocked: 'No load sent', unreachable: 'No answer', thin: 'Too little to tell', stopped: 'Stopped early', unsure: 'Can\'t tell' }[outcome],
  stoppedEarly: 'This run was stopped early, so it only tells what happened until then.',
  runFailed: (why: string) => `The run could not finish: ${why}`,
  todo: 'What to do now',
  copyImage: 'Copy as image',
  copyText: 'Copy as text',
  copied: 'Copied',
  copyRefused: 'The browser did not let us copy',
  savedImage: 'Saved as an image',
  saveHtml: 'Save as a file',
  again_: 'Run again',
  pushHarder: (rps: number) => `Push up to ${rate(rps)} requests/s`,
  checkLonger: 'Check longer',
  runLonger: 'Run longer',
  change: 'Change the plan',
  copyLink: 'Copy the link',
  compareLast: 'Compare with the run before',
  colRequests: 'Requests',
  colFailed: 'Failed',
  colP95: '95% within',
  colOrTime: ' or time',
  colLoad: 'Requests/s',
  firstHere: 'This is where it broke first',
  firstTogether: (n: number) => `It broke here and in ${s(n, 'other step')} at once`,
  firstBlocked: 'Nobody gets past this step',
  firstSilent: 'Not even the first step could be reached',
  folded: (from: number, to: number, n: number) => `Steps ${from} to ${to}: ${n} steps, all fine`,
  foldedSome: (from: number, to: number, bad: number) => `Steps ${from} to ${to}: trouble in ${bad}`,
  showAll: 'Show them',
  showFewer: 'Show fewer steps',
  key: { ok: 'fine', slow: 'slow now and then', fail: 'fails', broke: 'broke', brokeByLoad: 'broke under load', blocked: 'fails every time', unknown: 'too few to judge' },
  stateWord: (state: State) =>
    ({ ok: 'fine', failing: 'goes wrong now and then', broken: 'broke', blocked: 'fails every time', thin: 'too few to judge', unseen: 'nobody got here' })[state],
  failuresTitle: 'What went wrong, one example of each',
  failuresHow: 'Look these requests up in your server log by their time.',
  failureCount: (n: number) => `${comma(n)}×`,
  failureSlow: (ms: number) => `took ${millis(ms, 'en')}`,
  failureClass: (c: string) =>
    ({ timeout: 'no answer in time', transport: 'the connection broke', login: 'sent to the login page', incomplete: 'the answer lacked a value the next step needs', unprepared: 'a value from an earlier step was missing' })[c] ?? c,
  numbers: 'All numbers',
  aloneBefore: 'Alone, before',
  inCrowd: 'In the crowd',
  aloneAfter: 'Alone, after',
  okOf: (ok: number, n: number) => `${comma(ok)} of ${comma(n)} fine`,
  total: (n: number, visits: number) => `${s(n, 'request')} in ${s(visits, 'visit')} under load.`,
  spread: (p50: string, p95: string, p99: string) => `Half were answered within ${p50}, 95% within ${p95}, 99% within ${p99}.`,
  noVerdict: 'This run did not ask what breaks first, so there are only numbers.',
  noFindings: 'Nothing unusual in them.',
  noRequests: 'No request was sent.',
  notLoaded: 'This result could not be loaded.',

  // --- result: the way on when the test itself has to change
  fixTitle: (step: string) => `Fix ${step} and try again`,
  serverSaid: 'The server said',
  fixCurl: 'Paste the request as your browser sent it (Copy as cURL), or fill it in below.',
  fixAddress: 'Change the address',
  fixGo: 'Try again',
  fixSkip: 'Leave this step out',
  fixIgnore: 'Send the load anyway',

  // --- past runs
  runsTitle: 'Past runs',
  runsNone: 'No runs yet',
  runsNotLoaded: 'Could not load the past runs.',
  runsNoneWhy: 'Every run is kept here, on this computer, with its answer.',
  runsAdd: 'Add a log',
  runsPick: 'Pick two runs to compare them.',
  runsCompare: 'Compare the two',
  runsRunning: 'running now',
  runsEnded: 'ended without an answer',
  pick: (name: string) => `Pick ${name}`,

  compareTitle: (from: number, to: number) =>
    to > from ? `It now takes ${rate(to)} requests/s before it breaks. It was ${rate(from)}.` : `It now breaks at ${rate(to)} requests/s. It was ${rate(from)}.`,
  compareFixed: (rps: number) => `Nothing breaks any more, up to ${rate(rps)} requests/s`,
  compareBroken: (step: string) => `${step} breaks now. It did not before.`,
  compareBugGone: (step: string) => `The bug in ${step} is gone.`,
  compareBugNew: (step: string) => `${step} has a bug now. It did not show before.`,
  compareAccepted: (step: string) => `The server does not refuse ${step} any more.`,
  compareRefused: (step: string) => `The server refuses ${step} now. It did not before.`,
  compareUnblocked: (step: string) => `${step} lets visitors through now`,
  compareBlocked: (step: string) => `Nobody gets past ${step} now. Before, visitors did.`,
  compareLeftOut: (step: string) => `The later run leaves out ${step}, where the problem was.`,
  compareSame: 'About the same as before',
  compareOther: 'The two runs side by side',
  compareLoad: 'The two runs pushed to different loads, so compare the breaking points, not the shares.',
  earlier: 'Earlier',
  later: 'Later',
  peak: (l: Load) => (l.atOnce ? `${comma(l.atOnce)} visitors at once` : `up to ${rate(l.rps)} requests/s`),
  cardFoot: (name: string, visits: number, peak: Load) =>
    `${name ? name + ', ' : ''}${s(visits, 'visit')}, ${peak.atOnce ? 'all at once' : `up to ${rate(peak.rps)} requests/s`}`,

  // --- shared
  sharedNote: 'You are looking at a shared result.',
  savedNote: (at: string) => `Saved from tmula, run of ${at}.`,
  notFound: 'This run is not known here.',
  notFoundWhy: 'tmula keeps the latest runs only. It may also have run on another computer.',
  linkExpired: 'This link does not work any more.',
  backToStart: 'Back to the start',
}

export type Text = typeof en

const ko: Text = {
  tagline: '무엇이 먼저 무너질까?',
  pastRuns: '지난 실행',
  otherLanguage: 'English',
  engineGone: 'tmula와 연결이 끊겼어요. 터미널에서 tmula가 켜져 있는지 확인하세요.',
  reconnect: '다시 연결',
  loading: '불러오는 중이에요…',
  failed: (detail) => `잘 안 됐어요: ${detail}`,
  brokeOff: '연결이 도중에 끊겼어요. 다시 해 보세요.',
  notFromTmula: (status) => `tmula가 아닌 곳에서 답이 왔어요(${status}). 중간에 프록시가 있는지 확인하세요.`,
  crashed: '이 화면을 보여 드리지 못했어요',
  crashedWhy: 'tmula의 잘못이에요. 실행과 결과는 그대로 남아 있어요.',

  startTitle: '로그를 넣으면, 사람이 몰릴 때 어디가 먼저 무너지는지 알려 드려요',
  startLead:
    '사람들이 실제로 지나간 길을 로그에서 배워요. 같은 길로 가상 방문자를 점점 늘려 보내고, 무너진 까닭이 부하인지 원래 있던 버그인지 가려 줘요.',
  drop: '액세스 로그를 여기에 놓거나, 눌러서 고르세요',
  dropFormats: 'nginx, Apache, JSON 등 대부분의 형식을 알아서 읽어요. .gz도 괜찮아요. OpenAPI 문서나 HAR 기록도 돼요.',
  staysHere: '파일은 이 컴퓨터를 벗어나지 않아요.',
  goesTo: (host) => `파일은 ${host}에 있는 tmula로 보내져요.`,
  paste: '로그를 붙여 넣기',
  pasteLabel: '로그 내용',
  pasteGo: '이 로그 읽기',
  pastedName: '붙여 넣은 로그',
  demo: '예제 쇼핑몰로 해 보기',
  demoWhy: '지금 로그가 없으면 이걸로 보세요. 일부러 고장 내 둔 작은 쇼핑몰이 로그와 함께 이 컴퓨터에서 켜져요.',
  demoName: '예제 쇼핑몰',
  demoStarting: '예제 쇼핑몰을 켜는 중이에요…',
  demoFailed: '예제 쇼핑몰을 켜지 못했어요.',
  reading: (name) => `${name} 읽는 중이에요…`,
  noJourney: (name) => `${name}에서는 사람들이 지나간 길을 찾지 못했어요.`,
  unreadableFile: '브라우저가 파일을 읽지 못했어요. 파일이 옮겨졌거나 폴더일 수 있어요.',
  recent: '최근 실행',
  seeAll: '모두 보기',

  reviewTitle: (n) => `방문자들은 ${n}단계를 지나가요`,
  learnedFrom: (visits, requests) => `방문 ${comma(visits)}번, 요청 ${comma(requests)}건에서 배웠어요.`,
  nothingSent: '아직 아무것도 보내지 않았어요.',
  leftOut: '제외한 것',
  leftAssets: (n) => `이미지와 스크립트 ${comma(n)}건`,
  leftChecks: (n) => `상태 확인 ${comma(n)}건`,
  leftBots: (n) => `봇이 보낸 요청 ${comma(n)}건`,
  leftNeverWorked: (n) => `한 번도 성공한 적 없는 요청 ${comma(n)}건`,
  leftDeletes: (n, at) => `삭제 요청 ${comma(n)}건${at.length > 0 ? `(${at.slice(0, 3).join(', ')}${at.length > 3 ? ` 외 ${at.length - 3}곳` : ''})` : ''}`,
  leftSites: (n) => `다른 사이트로 간 요청 ${comma(n)}건`,
  leftUnreadable: (n) => `읽지 못한 줄 ${comma(n)}개`,
  leftOther: (n) => `기술적인 요청 ${comma(n)}건`,
  leftRare: (n) => `드물게 쓰인 주소 ${comma(n)}개`,
  failedBefore: '로그에 이미 실패로 남아 있던 요청',
  failedOf: (failed, total, status) => `${comma(total)}건 중 ${comma(failed)}건이 ${status}`,
  unreadableLines: '읽지 못한 줄',
  fewVisits: (n) => `방문이 ${comma(n)}번뿐이라 실제와 다를 수 있어요. 하루치 로그면 더 정확해요.`,
  oneClient:
    '모든 요청이 같은 주소에서 와서 방문자를 구분하지 못했어요. 요청 비율은 맞지만 순서는 짐작이에요. 로그에 X-Forwarded-For를 남기면 해결돼요.',
  botsKept: '이 로그는 거의 다 스크립트가 보낸 요청이에요. 그래서 스크립트의 여정이에요.',
  truncated: '로그가 너무 길어서 끝까지 읽지 못했어요.',
  tailOnly: (mb) => `파일이 커서 마지막 ${mb}MB만 읽었어요.`,
  severalSites: ([first, ...others]) =>
    `사이트 ${others.length + 1}곳의 요청이 섞여 있어서 ${first}의 여정만 담았어요. 뺀 곳: ${others.slice(0, 3).join(', ')}${others.length > 3 ? ` 외 ${others.length - 3}곳` : ''}. 다른 곳은 터미널에서 --site로 고를 수 있어요.`,
  madeUp: (who) => `로그에 실제 사람의 이메일이나 전화번호가 있어서, 시험에는 지어낸 값(${who.join(', ')})을 써요.`,
  entry: '방문자가 들어와요',
  colStep: '단계',
  colReach: '여기까지 오는 방문자',
  again: (share) => `${share}는 바로 한 번 더 해요`,
  inputs: (n) => `로그에 있던 주소 ${comma(n)}개를 섞어 보내요`,
  leaveOut: '빼기',
  putBack: '다시 넣기',
  edit: '고치기',
  done: '다 고쳤어요',
  address: '주소',
  body: '요청 본문',
  noBody: '요청 본문이 비어 있어요',
  eachOwn: '방문자마다 달라야 하는 값은 {{.visitor}}로 적으세요. 예: kim-{{.visitor}}@example.com',
  deletes: '무언가를 지우는 단계예요',
  hasGap: (gap) => `${gap} 자리에 값이 필요해요`,

  blanksTitle: (n) => `요청 본문이 비어 있는 단계가 ${n}개 있어요`,
  blanksNone: '로그인이 필요한 서버인가요?',
  blanksAgain: '요청을 다시 붙여 넣으세요',
  blanksMore: '요청 더 붙여 넣기',
  blanksWhy: '무엇을 보내는지는 로그에도 API 문서에도 나오지 않아요. 브라우저에서 가져올 수 있어요.',
  blanksHow: '개발자 도구를 열고, 네트워크 탭에서 요청을 오른쪽 클릭해 “cURL로 복사”를 누른 다음 여기에 붙여 넣으세요. 여러 개를 한꺼번에 넣어도 돼요.',
  blanksLogin: '로그인한 채로 보낸 요청을 넣으면, 그 쿠키나 토큰을 모든 단계에 함께 보내요.',
  blanksOptional: '그냥 시작해도 돼요. 서버가 거절하면 뭐라고 했는지 보여 드려요.',
  curlLabel: 'cURL로 복사한 요청',
  filled: (steps) => `채웠어요: ${steps}`,
  filledLogin: (headers) => `로그인 정보를 가져왔어요(${headers}). 모든 단계에 함께 보내고, 디스크에는 남기지 않아요.`,
  keptAddresses: (steps) => `여러 주소로 보내는 단계라서 붙여 넣은 주소는 쓰지 않아요: ${steps}. 모두 그 주소로 보내려면 단계를 고쳐서 직접 적으세요.`,
  unmatched: (requests) => `이 여정에 맞는 단계가 없는 요청이에요: ${requests}`,
  withheld: (names) => {
    const others = names.filter((n) => n !== LOGIN)
    return [
      ...(names.length > others.length ? ['방문자들이 어떻게 로그인했는지는 저장하지 않아요. 터미널에서 다시 실행하거나, 로그인한 채로 보낸 요청을 붙여 넣으세요. 붙여 넣으면 모두가 그 로그인을 함께 써요.'] : []),
      ...(others.length > 0 ? [`비밀일 수 있는 값은 저장하지 않아서 ${others.join(', ')} 값이 비어 있어요. 시작하기 전에 요청을 다시 붙여 넣으세요.`] : []),
    ].join(' ')
  },
  forgotten: '단계에 적거나 붙여 넣은 내용은 저장하지 않아서 새로고침한 뒤에는 사라져요. 다시 넣어 주세요.',
  recordedLogin: (names) => `기록에 로그인 정보가 들어 있어요(${names}). 방문자들이 함께 보내고, 디스크에는 남기지 않아요.`,

  where: '어디로 보낼까요?',
  whereHint: '시험할 서버의 주소예요. 고객이 쓰는 서버 말고요.',
  checking: '확인하고 있어요…',
  answered: (request, status, ms) => `응답해요. ${request} 요청에 ${status}, ${millis(ms, 'ko')} 걸렸어요.`,
  answered404: (request) => `응답은 하는데 ${request} 주소가 없어요(404). 로그를 남긴 그 서비스가 맞나요?`,
  answeredLogin: (request, status) => `응답은 하는데 ${request} 요청에는 로그인이 필요해요(${status}). 로그인한 채로 보낸 요청을 붙여 넣으세요.`,
  answeredLoggedIn: (request, status) => `응답해요. ${request} 요청에는 로그인이 필요한데(${status}), 넣은 로그인 정보를 함께 보낼게요.`,
  answered5xx: (request, status) => `응답은 하는데 ${request} 요청이 바로 실패해요(${status}).`,
  problem: (p) =>
    ({
      invalid: '주소가 아니에요. http://localhost:3000 처럼 적어 주세요.',
      refused: '그 주소에서 응답하는 서버가 없어요. 서버가 켜져 있는지, 포트가 맞는지 확인하세요.',
      'not-found': '그런 이름의 서버가 없어요.',
      timeout: '5초 안에 응답이 없어요.',
      tls: '보안 연결에 실패했어요. 이 컴퓨터가 믿지 않는 인증서이거나, HTTPS를 쓰지 않는 포트예요.',
      other: '그 포트에 무언가 켜져 있지만 HTTP로 답하지 않아요. 포트가 맞는지 확인하세요.',
    })[p],
  useInstead: (url) => `${url} 주소로 바꾸기`,
  trustCertificate: '그래도 이 인증서를 믿기(자체 서명)',
  realQuestion: (host) => `${host} 서버를 실제 고객이 쓰나요?`,
  realNo: '아니요, 시험용이에요',
  realYes: '네, 고객이 써요',
  realWarn: '고객이 느려지는 걸 겪을 수 있고, 진짜 주문이나 계정이 만들어질 수 있어요.',
  skipWrites: (n) => `데이터를 바꾸는 단계 ${n}개 빼기`,

  push: '부하를 얼마나 줄까요?',
  pushUsual: '가장 붐빈 1분만큼',
  pushTimes: (n) => `그 ${n}배`,
  pushPlain: (rps) => `초당 ${rate(rps)}건`,
  pushOwn: '직접 정하기',
  pushUnit: '초당 요청 수',
  people: (n) => `동시에 ${comma(n)}명쯤`,
  promise: (host, rps, minutes) => `${minutes}분쯤 걸려요. ${host} 서버에 처음에는 한 명씩 보내고, 초당 ${rate(rps)}건이 될 때까지 점점 늘려요.`,
  go: '시작하기',
  goNeedsTarget: '주소를 넣으면 시작할 수 있어요.',
  goNeedsAnswer: '위 질문에 답하면 시작할 수 있어요.',
  goNeedsRate: '초당 요청 수를 넣으면 시작할 수 있어요.',
  goNeedsStep: '단계를 모두 뺐어요. 하나라도 다시 넣으면 시작할 수 있어요.',
  goAnyway: '실제 서비스에 부하 보내기',
  starting: '시작하는 중이에요…',
  stillGoing: '이 서버로 보내는 실행이 아직 돌고 있어요. 둘이 겹치면 서로의 부하를 서버 탓으로 잘못 재요.',
  watchIt: '보러 가기',
  stopAndStart: '멈추고 새로 시작하기',

  phaseTitle: (p) =>
    ({
      alone: '먼저 한 명씩 보내 보고 있어요',
      crowd: '방문자를 점점 늘리고 있어요. 아직 무너진 단계가 없어요.',
      hold: '여기가 가장 센 부하예요. 계속 버티는지 보고 있어요.',
      recover: '부하를 멈췄어요. 서버가 회복되기를 기다리고 있어요.',
      replay: '실패한 방문을 한 명씩 다시 보내고 있어요. 부하 때문인지 버그인지 가려요.',
      cleanup: '시험용 계정을 지우고 있어요',
      done: '답을 정리하고 있어요',
    })[p],
  breaking: (step, rps) => `초당 ${rate(rps)}건쯤에서 ${step} 단계가 무너졌어요`,
  liveNow: (rps) => `지금 초당 ${rate(rps)}건`,
  livePeople: (n) => `, 동시에 ${comma(n)}명이 있는 셈이에요`,
  sent: (n) => `요청 ${comma(n)}건을 보냈어요`,
  secondsLeft: (n) => `${n}초 남았어요`,
  lastVisits: '마지막 방문이 끝나기를 기다려요',
  asking: (step, tries) => `${step}: ${tries}번째 확인`,
  deleted: (n, all) => `계정 ${comma(all)}개 중 ${comma(n)}개를 지웠어요`,
  stop: '멈추기',
  stopping: '멈추는 중이에요…',

  plate: (outcome, cause, fix) =>
    outcome === 'bug' && fix
      ? '서버가 거절함'
      : outcome === 'broke' || outcome === 'bug'
      ? { load: '부하 때문', bug: '부하가 아니라 버그', both: '버그에 부하까지', lasting: '회복하지 못함', unclear: '부하인지 버그인지 아직 몰라요' }[cause ?? 'unclear']
      : { held: '무너지지 않음', blocked: '부하는 보내지 않음', unreachable: '응답 없음', thin: '판단하기 일러요', stopped: '중간에 멈춤', unsure: '확인하지 못함' }[outcome],
  stoppedEarly: '중간에 멈춘 실행이라 그때까지의 결과예요.',
  runFailed: (why) => `실행을 끝내지 못했어요: ${why}`,
  todo: '이제 할 일',
  copyImage: '이미지로 복사',
  copyText: '텍스트로 복사',
  copied: '복사했어요',
  copyRefused: '브라우저가 복사를 막았어요',
  savedImage: '이미지로 저장했어요',
  saveHtml: '파일로 저장',
  again_: '다시 돌리기',
  pushHarder: (rps) => `초당 ${rate(rps)}건까지 올려 보기`,
  checkLonger: '더 오래 확인하기',
  runLonger: '더 오래 돌리기',
  change: '계획 고치기',
  copyLink: '링크 복사',
  compareLast: '바로 앞 실행과 비교',
  colRequests: '요청',
  colFailed: '실패',
  colP95: '응답 시간(95%)',
  colOrTime: ' 또는 시간',
  colLoad: '초당 요청',
  firstHere: '여기서 가장 먼저 무너졌어요',
  firstTogether: (n) => `여기와 다른 ${n}단계가 함께 무너졌어요`,
  firstBlocked: '이 단계는 아무도 지나가지 못해요',
  firstSilent: '첫 단계에도 닿지 못했어요',
  folded: (from, to, n) => `${from}~${to}번. ${n}단계 모두 괜찮아요`,
  foldedSome: (from, to, bad) => `${from}~${to}번. ${bad}단계에 문제`,
  showAll: '펼치기',
  showFewer: '괜찮은 단계 접기',
  key: { ok: '괜찮음', slow: '가끔 느림', fail: '실패함', broke: '무너짐', brokeByLoad: '부하로 무너짐', blocked: '매번 실패함', unknown: '아직 판단 못 함' },
  stateWord: (state) =>
    ({ ok: '괜찮아요', failing: '가끔 잘못돼요', broken: '무너졌어요', blocked: '매번 실패해요', thin: '판단하기 일러요', unseen: '아무도 오지 않았어요' })[state],
  failuresTitle: '무엇이 잘못됐는지, 종류마다 하나씩',
  failuresHow: '서버 로그에서 같은 시각의 요청을 찾아보세요.',
  failureCount: (n) => `${comma(n)}건`,
  failureSlow: (ms) => `${millis(ms, 'ko')} 걸림`,
  failureClass: (c) =>
    ({ timeout: '제때 답이 없었어요', transport: '연결이 끊겼어요', login: '로그인 화면으로 넘어갔어요', incomplete: '다음 단계에 필요한 값이 답에 없었어요', unprepared: '앞 단계에서 받아야 할 값이 없었어요' })[c] ?? c,
  numbers: '숫자 모두 보기',
  aloneBefore: '혼자, 부하 전',
  inCrowd: '몰렸을 때',
  aloneAfter: '혼자, 부하 후',
  okOf: (ok, n) => `${comma(n)}번 중 ${comma(ok)}번 괜찮음`,
  total: (n, visits) => `부하를 보내는 동안 방문 ${comma(visits)}번, 요청 ${comma(n)}건이 나갔어요.`,
  spread: (p50, p95, p99) => `절반은 ${p50}, 95%는 ${p95}, 99%는 ${p99} 안에 답을 받았어요.`,
  noVerdict: '무엇이 먼저 무너지는지 묻지 않은 실행이라 숫자만 있어요.',
  noFindings: '눈에 띄는 문제는 없어요.',
  noRequests: '보낸 요청이 없어요.',
  notLoaded: '이 결과를 불러오지 못했어요.',

  fixTitle: (step) => `${step} 단계를 고치고 다시 해 보기`,
  serverSaid: '서버 응답',
  fixCurl: '브라우저가 보낸 요청을 그대로 붙여 넣거나(cURL로 복사), 아래에 직접 적으세요.',
  fixAddress: '주소 바꾸기',
  fixGo: '다시 해 보기',
  fixSkip: '이 단계를 빼고 하기',
  fixIgnore: '그래도 부하 보내기',

  runsTitle: '지난 실행',
  runsNone: '아직 실행이 없어요',
  runsNotLoaded: '지난 실행을 불러오지 못했어요.',
  runsNoneWhy: '실행할 때마다 답과 함께 이 컴퓨터에 남아요.',
  runsAdd: '로그 넣기',
  runsPick: '두 개를 고르면 비교할 수 있어요.',
  runsCompare: '두 실행 비교하기',
  runsRunning: '지금 도는 중이에요',
  runsEnded: '답 없이 끝났어요',
  pick: (name) => `${name} 고르기`,

  compareTitle: (from, to) =>
    to > from ? `이제 초당 ${rate(to)}건까지 버텨요. 전에는 ${rate(from)}건이었어요.` : `이제 초당 ${rate(to)}건에서 무너져요. 전에는 ${rate(from)}건이었어요.`,
  compareFixed: (rps) => `이제 초당 ${rate(rps)}건까지 무너지는 단계가 없어요`,
  compareBroken: (step) => `이제 ${step} 단계가 무너져요. 전에는 괜찮았어요.`,
  compareBugGone: (step) => `${step} 단계의 버그가 사라졌어요.`,
  compareBugNew: (step) => `이제 ${step} 단계에 버그가 있어요. 전에는 보이지 않았어요.`,
  compareAccepted: (step) => `이제 서버가 ${step} 단계를 거절하지 않아요.`,
  compareRefused: (step) => `이제 서버가 ${step} 단계를 거절해요. 전에는 그러지 않았어요.`,
  compareUnblocked: (step) => `이제 ${step} 단계를 지나갈 수 있어요`,
  compareBlocked: (step) => `이제 ${step} 단계에서 막혀요. 전에는 지나갔어요.`,
  compareLeftOut: (step) => `문제였던 ${step} 단계가 나중 실행에는 없어요.`,
  compareSame: '전과 거의 같아요',
  compareOther: '두 실행을 나란히 놓았어요',
  compareLoad: '두 실행의 부하가 달라요. 실패 비율 말고 무너지기 시작한 지점을 비교하세요.',
  earlier: '먼저',
  later: '나중',
  peak: (l) => (l.atOnce ? `방문자 ${comma(l.atOnce)}명이 한꺼번에` : `최대 초당 ${rate(l.rps)}건`),
  cardFoot: (name, visits, peak) => `${name ? name + ', ' : ''}방문 ${comma(visits)}번, ${peak.atOnce ? '한꺼번에' : `최대 초당 ${rate(peak.rps)}건`}`,

  sharedNote: '공유받은 결과예요.',
  savedNote: (at) => `tmula에서 저장한 결과예요. ${at} 실행이에요.`,
  notFound: '여기에는 없는 실행이에요.',
  notFoundWhy: 'tmula는 최근 실행만 남겨 둬요. 다른 컴퓨터에서 돌린 실행일 수도 있어요.',
  linkExpired: '더는 쓸 수 없는 링크예요.',
  backToStart: '처음으로',
}

export const texts: Record<Lang, Text> = { en, ko }

/** A run on the sample shop is called that in the language it was started in. */
export const isDemo = (name: string) => Object.values(texts).some((t) => t.demoName === name)
export const runName = (name: string, t: Text) => (isDemo(name) ? t.demoName : name)

const KEY = 'tmula.lang'

/** The language the reader picked before, or else the one of the browser. */
export function firstLang(): Lang {
  try {
    const picked = localStorage.getItem(KEY)
    if (picked === 'en' || picked === 'ko') return picked
  } catch {
    // storage is off
  }
  return navigator.language.toLowerCase().startsWith('ko') ? 'ko' : 'en'
}

export function rememberLang(lang: Lang) {
  try {
    localStorage.setItem(KEY, lang)
  } catch {
    // storage is off; the choice holds until the page is closed
  }
}

export const LangContext = createContext<Lang>('en')

export function useText(): { t: Text; lang: Lang } {
  const lang = useContext(LangContext)
  return { t: texts[lang], lang }
}
