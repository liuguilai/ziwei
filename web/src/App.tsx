import { useEffect, useMemo, useState } from "react";
import { api } from "./api";
import { translate, type Locale } from "./i18n";

type Theme = { key: string; title: string; claims: { text: string; layer: string }[] };
type Preview = {
  authoritative: boolean;
  unknown_time?: boolean;
  notice?: string;
  normalization?: { notice?: string };
  chart?: { palaces: Palace[]; wuxingJuName?: string; mingZhu?: string; shenZhu?: string };
  themes?: Theme[];
  engine_input?: { year: number; month: number; day: number; hour: number; gender: string; leapMonth: string };
};
type Palace = { name: string; branch: number; stars: { name: string; type: string; brightnessRaw?: string }[]; isMingGong?: boolean };
type Me = { authenticated: boolean; email?: string; light_remaining?: number; csrf: string; id?: string };
type Report = { title: string; chapters: { title: string; claims: { text: string; layer: string }[] }[]; scenario_note: { title: string; claims: { text: string; layer: string }[] } };

const cities = [
  { id: "taipei", name: "台北", zone: "Asia/Taipei", lng: 121.5654 },
  { id: "hongkong", name: "香港", zone: "Asia/Hong_Kong", lng: 114.1694 },
  { id: "shanghai", name: "上海", zone: "Asia/Shanghai", lng: 121.4737 },
  { id: "singapore", name: "新加坡", zone: "Asia/Singapore", lng: 103.8198 },
  { id: "tokyo", name: "東京", zone: "Asia/Tokyo", lng: 139.6917 },
  { id: "toronto", name: "多倫多", zone: "America/Toronto", lng: -79.3832 },
  { id: "newyork", name: "紐約", zone: "America/New_York", lng: -74.006 },
  { id: "vancouver", name: "溫哥華", zone: "America/Vancouver", lng: -123.1207 },
  { id: "sydney", name: "雪梨", zone: "Australia/Sydney", lng: 151.2093 },
  { id: "london", name: "倫敦", zone: "Europe/London", lng: -0.1276 },
];

const branchNames = ["子", "丑", "寅", "卯", "辰", "巳", "午", "未", "申", "酉", "戌", "亥"];

export function App() {
  const [locale, setLocale] = useState<Locale>(() => (localStorage.getItem("xingxu-locale") as Locale) || "zh-Hant");
  const [path, setPath] = useState(window.location.pathname);
  const [me, setMe] = useState<Me | null>(null);
  const [error, setError] = useState("");
  const t = (key: Parameters<typeof translate>[1]) => translate(locale, key);
  const csrf = me?.csrf || "";

  useEffect(() => {
    document.documentElement.lang = locale;
    localStorage.setItem("xingxu-locale", locale);
  }, [locale]);
  useEffect(() => {
    const onPop = () => setPath(window.location.pathname);
    window.addEventListener("popstate", onPop);
    api<Me>("/api/auth/csrf", "").then((c) => api<Me>("/api/auth/me", c.csrf)).then(setMe).catch((e) => setError(String(e)));
    return () => window.removeEventListener("popstate", onPop);
  }, []);

  function go(next: string) {
    window.history.pushState({}, "", next);
    setPath(next);
    setError("");
  }

  return (
    <div className="shell">
      <header className="nav">
        <a className="brand" href="/" onClick={(e) => { e.preventDefault(); go("/"); }}>{t("brand")} Ziwei AI</a>
        <nav>
          <a href="/start" onClick={(e) => { e.preventDefault(); go("/start"); }}>{t("start")}</a>
          <a href="/pricing" onClick={(e) => { e.preventDefault(); go("/pricing"); }}>{t("pricing")}</a>
          <a href="/guides">{t("guides")}</a>
          <a href="/account" onClick={(e) => { e.preventDefault(); go(me?.authenticated ? "/account" : "/login"); }}>{me?.authenticated ? t("account") : t("login")}</a>
          <button className="ghost" type="button" onClick={() => setLocale(locale === "zh-Hant" ? "zh-Hans" : "zh-Hant")}>{t("lang")}</button>
        </nav>
      </header>
      {error && <p className="error">{error}</p>}
      {path === "/" && <Home t={t} go={go} />}
      {path === "/start" && me && <Start t={t} csrf={csrf} me={me} setMe={setMe} go={go} setError={setError} scenario="work" />}
      {path.startsWith("/start/") && me && <Start t={t} csrf={csrf} me={me} setMe={setMe} go={go} setError={setError} scenario={path.split("/")[2] || "work"} />}
      {path === "/pricing" && <Pricing t={t} />}
      {path === "/login" && me && <Auth t={t} csrf={csrf} setMe={setMe} go={go} setError={setError} />}
      {path === "/account" && me && <Account t={t} csrf={csrf} me={me} setMe={setMe} go={go} />}
    </div>
  );
}

function Home({ t, go }: { t: (k: Parameters<typeof translate>[1]) => string; go: (p: string) => void }) {
  const entries = [
    ["/start/work", t("work")],
    ["/start/relationship", t("relationship")],
    ["/start/year", t("year")],
    ["/start/chart", t("chartOnly")],
  ] as const;
  return (
    <section className="hero">
      <div>
        <p className="tag">ZIWEI AI</p>
        <h1>{t("tagline")}</h1>
        <p className="muted">{t("disclaimer")}</p>
        <div className="grid" style={{ marginTop: "1.2rem" }}>
          {entries.map(([href, label]) => (
            <button key={href} type="button" onClick={() => go(href)}>{label}</button>
          ))}
        </div>
      </div>
      <aside className="panel">
        <p className="tag">US$14.90</p>
        <h2>{t("pricing")}</h2>
        <p>六章報告、一個場景成果、30 天 8 次深問與 4 次輕量周讀。一次合理修正，最多兩個候選盤。</p>
        <p className="muted">{t("notice")}</p>
      </aside>
    </section>
  );
}

function Pricing({ t }: { t: (k: Parameters<typeof translate>[1]) => string }) {
  return (
    <section className="panel" style={{ marginTop: "1.5rem" }}>
      <h1>{t("pricing")} · explore_v1_usd1490</h1>
      <p>一次 US$14.90。付費窗是付款後 720 小時。窗結束後，已購文稿仍可閱讀與導出。免費層仍是完整排盤、三個主題、三次輕問。</p>
      <p>{t("disclaimer")}</p>
    </section>
  );
}

function Auth(props: { t: (k: Parameters<typeof translate>[1]) => string; csrf: string; setMe: (m: Me) => void; go: (p: string) => void; setError: (s: string) => void }) {
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  async function submit(path: string) {
    try {
      await api(path, props.csrf, { method: "POST", body: JSON.stringify({ email, password, locale: "zh-Hant" }) });
      const me = await api<Me>("/api/auth/me", props.csrf);
      props.setMe(me);
      props.go("/account");
    } catch (err) {
      props.setError(err instanceof Error ? err.message : String(err));
    }
  }
  return (
    <form className="panel" style={{ marginTop: "1.5rem", maxWidth: 460 }} onSubmit={(e) => { e.preventDefault(); void submit("/api/auth/login"); }}>
      <h1>{props.t("login")}</h1>
      <label>{props.t("email")}<input value={email} onChange={(e) => setEmail(e.target.value)} type="email" required /></label>
      <label>{props.t("password")}<input value={password} onChange={(e) => setPassword(e.target.value)} type="password" minLength={10} required /></label>
      <div className="row">
        <button type="submit">{props.t("login")}</button>
        <button type="button" className="ghost" onClick={() => void submit("/api/auth/register")}>{props.t("register")}</button>
      </div>
    </form>
  );
}

function Account(props: { t: (k: Parameters<typeof translate>[1]) => string; csrf: string; me: Me; setMe: (m: Me) => void; go: (p: string) => void }) {
  const [charts, setCharts] = useState<{ id: string; role: string; created_at: string }[]>([]);
  useEffect(() => {
    if (!props.me.authenticated) return;
    api<{ charts: { id: string; role: string; created_at: string }[] }>("/api/charts", props.csrf).then((r) => setCharts(r.charts || [])).catch(() => setCharts([]));
  }, [props.csrf, props.me.authenticated]);
  return (
    <section style={{ marginTop: "1.5rem" }}>
      <h1>{props.t("account")}</h1>
      <p>{props.me.email} · {props.t("remaining")} {props.me.light_remaining ?? 0}</p>
      <button className="ghost" type="button" onClick={async () => { await api("/api/auth/logout", props.csrf, { method: "POST", body: "{}" }); props.setMe(await api<Me>("/api/auth/me", props.csrf)); props.go("/"); }}>
        {props.t("logout")}
      </button>
      <h2>{props.t("shelf")}</h2>
      <ul>{charts.map((c) => <li key={c.id}>{c.role} · {c.id.slice(0, 8)} · {c.created_at.slice(0, 19)}</li>)}</ul>
    </section>
  );
}

function Start(props: {
  t: (k: Parameters<typeof translate>[1]) => string;
  csrf: string;
  me: Me;
  setMe: (m: Me) => void;
  go: (p: string) => void;
  setError: (s: string) => void;
  scenario: string;
}) {
  const city = cities[0];
  const [place, setPlace] = useState(city.id);
  const [date, setDate] = useState("1990-05-09");
  const [time, setTime] = useState("10:30");
  const [gender, setGender] = useState("female");
  const [dst, setDst] = useState("wall");
  const [preview, setPreview] = useState<Preview | null>(null);
  const [chartId, setChartId] = useState("");
  const [question, setQuestion] = useState("這個工作主題可以怎麼用來準備一次對話？");
  const [answer, setAnswer] = useState<Theme["claims"]>([]);
  const [entitlement, setEntitlement] = useState("");
  const [report, setReport] = useState<Report | null>(null);
  const [pdfURL, setPdfURL] = useState("");
  const selected = useMemo(() => cities.find((c) => c.id === place) || cities[0], [place]);
  const scenario = ["work", "relationship", "year"].includes(props.scenario) ? props.scenario : "work";

  function payload() {
    const [year, month, day] = date.split("-").map(Number);
    const [hour, minute] = time.split(":").map(Number);
    return {
      calendar: "solar", year, month, day, time_mode: "clock", clock_hour: hour, clock_minute: minute,
      timezone: selected.zone, longitude: selected.lng, gender, late_zishi: "next-day", leap_month: "split", dst_choice: dst,
    };
  }

  async function runPreview() {
    props.setError("");
    try {
      const data = await api<Preview>("/api/charts/preview", props.csrf, { method: "POST", body: JSON.stringify(payload()) });
      setPreview(data);
      if (data.engine_input) void checkLocal(data.engine_input).catch(() => undefined);
    } catch (err) {
      props.setError(err instanceof Error ? err.message : String(err));
    }
  }

  async function checkLocal(input: NonNullable<Preview["engine_input"]>) {
    const win = window as unknown as { XingxuEngine?: { computeChart: (v: unknown) => unknown } };
    if (!win.XingxuEngine) {
      await new Promise<void>((resolve, reject) => {
        const s = document.createElement("script");
        s.src = "/chart-engine.js";
        s.onload = () => resolve();
        s.onerror = () => reject(new Error("engine"));
        document.body.appendChild(s);
      });
    }
    win.XingxuEngine?.computeChart(input);
  }

  async function save() {
    if (!props.me.authenticated) { props.go("/login"); return; }
    const data = await api<{ id: string }>("/api/charts/commit", props.csrf, { method: "POST", body: JSON.stringify(payload()) });
    setChartId(data.id);
  }

  async function ask() {
    const claims = await api<{ claims: Theme["claims"] }>("/api/ask/light", props.csrf, { method: "POST", body: JSON.stringify({ chart_id: chartId, question }) });
    setAnswer(claims.claims);
    props.setMe(await api<Me>("/api/auth/me", props.csrf));
  }

  async function buy() {
    const data = await api<{ checkout: { entitlement_id: string } }>("/api/checkout/explore", props.csrf, { method: "POST", body: JSON.stringify({ chart_id: chartId, scenario }) });
    setEntitlement(data.checkout.entitlement_id);
  }

  async function pay() {
    await api("/api/checkout/stub-confirm", props.csrf, { method: "POST", body: JSON.stringify({ entitlement_id: entitlement }) });
  }

  async function generate() {
    const queued = await api<{ job_id: string }>("/api/reports/generate", props.csrf, { method: "POST", body: JSON.stringify({ entitlement_id: entitlement }) });
    const result = await poll(queued.job_id, props.csrf);
    const reportId = result.report_id;
    if (!reportId) return;
    const full = await api<{ body: Report }>(`/api/reports/${reportId}`, props.csrf);
    setReport(full.body);
    (window as unknown as { reportId?: string }).reportId = reportId;
  }

  async function exportPDF() {
    const reportId = (window as unknown as { reportId?: string }).reportId;
    if (!reportId) return;
    const queued = await api<{ job_id: string }>("/api/pdf", props.csrf, { method: "POST", body: JSON.stringify({ report_id: reportId }) });
    const result = await poll(queued.job_id, props.csrf);
    if (result.url) setPdfURL(result.url);
  }

  const palaces = preview?.chart?.palaces || [];
  return (
    <section style={{ marginTop: "1.2rem" }}>
      <div className="grid">
        <form className="panel" onSubmit={(e) => { e.preventDefault(); void runPreview(); }}>
          <h1>{props.t("birth")}</h1>
          <p className="muted">{props.t("disclaimer")}</p>
          <p className="muted">{props.t("unknown")}</p>
          <label>{props.t("date")}<input type="date" value={date} onChange={(e) => setDate(e.target.value)} required /></label>
          <label>{props.t("time")}<input type="time" value={time} onChange={(e) => setTime(e.target.value)} required /></label>
          <label>{props.t("city")}
            <select value={place} onChange={(e) => setPlace(e.target.value)}>{cities.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}</select>
          </label>
          <label>{props.t("gender")}
            <select value={gender} onChange={(e) => setGender(e.target.value)}><option value="female">{props.t("female")}</option><option value="male">{props.t("male")}</option></select>
          </label>
          <label>夏令時
            <select value={dst} onChange={(e) => setDst(e.target.value)}>
              <option value="wall">保持鐘面，不自動減一小時</option>
              <option value="standard">我確認要換成標準時（只減一次）</option>
            </select>
          </label>
          <button type="submit">{props.t("preview")}</button>
        </form>
        <div className="panel">
          <p className="tag">{preview?.authoritative === false ? "非權威預覽" : "尚未起盤"}</p>
          <p>{preview?.normalization?.notice || preview?.notice || props.t("notice")}</p>
          {preview?.chart && <p>{preview.chart.wuxingJuName} · 命主 {preview.chart.mingZhu} · 身主 {preview.chart.shenZhu}</p>}
          <div className="row">
            <button type="button" onClick={() => void save()} disabled={!preview?.chart}>{props.t("save")}</button>
            {chartId && <button type="button" className="ghost" onClick={() => void buy()}>{props.t("buy")}</button>}
            {entitlement && <button type="button" className="ghost" onClick={() => void pay()}>{props.t("stubPay")}</button>}
          </div>
          {entitlement && <div className="row"><button type="button" onClick={() => void generate()}>{props.t("generate")}</button>{report && <button type="button" className="ghost" onClick={() => void exportPDF()}>{props.t("pdf")}</button>}</div>}
          {pdfURL && <p><a href={pdfURL}>下載 PDF</a></p>}
        </div>
      </div>
      {palaces.length > 0 && (
        <div className="palaces" style={{ marginTop: "1rem" }}>
          {palaces.map((p) => (
            <article key={p.name} className={p.isMingGong ? "palace ming" : "palace"}>
              <strong>{p.name} · {branchNames[p.branch]}</strong>
              {p.stars.filter((s) => s.type === "major").map((s) => <div key={s.name}>{s.name}{s.brightnessRaw ? ` ${s.brightnessRaw}` : ""}</div>)}
            </article>
          ))}
        </div>
      )}
      {preview?.themes && (
        <div className="grid" style={{ marginTop: "1rem" }}>
          {preview.themes.map((theme) => (
            <article key={theme.key} className="card">
              <h3>{theme.title}</h3>
              {theme.claims.map((c, i) => <p key={i} className="claim"><span className="tag">{c.layer}</span> {c.text}</p>)}
            </article>
          ))}
        </div>
      )}
      {chartId && (
        <form className="panel" style={{ marginTop: "1rem" }} onSubmit={(e) => { e.preventDefault(); void ask(); }}>
          <h2>{props.t("light")}</h2>
          <input value={question} onChange={(e) => setQuestion(e.target.value)} />
          <button type="submit">{props.t("ask")}</button>
          {answer.map((c, i) => <p key={i}><span className="tag">{c.layer}</span> {c.text}</p>)}
        </form>
      )}
      {report && (
        <div style={{ marginTop: "1rem" }}>
          <h2>{report.title}</h2>
          {[...report.chapters, report.scenario_note].map((ch) => (
            <article key={ch.title} className="card" style={{ marginTop: "0.6rem" }}>
              <h3>{ch.title}</h3>
              {ch.claims.map((c, i) => <p key={i}><span className="tag">{c.layer}</span> {c.text}</p>)}
            </article>
          ))}
        </div>
      )}
    </section>
  );
}

async function poll(id: string, csrf: string) {
  for (let i = 0; i < 40; i++) {
    const view = await api<{ state: string; result?: string; error?: string }>(`/api/jobs/${id}`, csrf);
    if (view.state === "completed" && view.result) return JSON.parse(view.result) as { report_id?: string; url?: string };
    if (view.state === "dead") throw new Error(view.error || "job failed");
    await new Promise((r) => setTimeout(r, 400));
  }
  throw new Error("timeout");
}
