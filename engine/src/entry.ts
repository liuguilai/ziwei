/**
 * 星叙冻结排盘入口。
 *
 * 宫位与星曜只调用上游 ziwei-doushu（MIT）的 generateChart。
 * 时区、夏令时与真太阳时由 Go 规范化后再把 hour（0–11 时辰索引）传入此处。
 * 本文件不读取钟表小时，避免与 Go 侧重复校正。
 *
 * currentAge / isCurrentDaXian 依赖运行时日期，从权威包中剥离，
 * 由服务端按盘内大限区间另行标注。
 */
import { generateChart, type LunarMonthPolicy } from "../vendor/ziwei-doushu/algorithm";
import { lunarToSolar } from "../vendor/ziwei-doushu/lunar-solar";

export interface EngineInput {
  year: number;
  month: number;
  day: number;
  hour: number;
  gender: "male" | "female";
  leapMonth?: LunarMonthPolicy;
}

export function computeChart(input: EngineInput) {
  if (!input || typeof input !== "object") {
    throw new TypeError("engine input required");
  }
  const chart = generateChart(
    {
      year: Number(input.year),
      month: Number(input.month),
      day: Number(input.day),
      hour: Number(input.hour),
      gender: input.gender,
    },
    input.leapMonth ? { leapMonth: input.leapMonth } : undefined,
  );
  return stabilize(chart);
}

function stabilize(chart: any) {
  const palaces = Array.isArray(chart.palaces)
    ? chart.palaces.map((p: any) => {
        const copy = { ...p };
        delete copy.isCurrentDaXian;
        if (Array.isArray(copy.stars)) {
          copy.stars = copy.stars.map((s: any) => ({ ...s }));
        }
        return copy;
      })
    : [];
  return {
    birthInfo: {
      year: chart.birthInfo?.year,
      month: chart.birthInfo?.month,
      day: chart.birthInfo?.day,
      hour: chart.birthInfo?.hour,
      gender: chart.birthInfo?.gender,
      leapMonthPolicy: chart.birthInfo?.leapMonthPolicy,
    },
    lunarInfo: chart.lunarInfo,
    mingGongBranch: chart.mingGongBranch,
    shenGongBranch: chart.shenGongBranch,
    wuxingJu: chart.wuxingJu,
    wuxingJuName: chart.wuxingJuName,
    ziweiPos: chart.ziweiPos,
    palaces,
    daXians: chart.daXians,
    mingZhu: chart.mingZhu,
    shenZhu: chart.shenZhu,
    yinYangGender: chart.yinYangGender,
  };
}

function clean(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(clean);
  if (value && typeof value === "object") {
    const out: Record<string, unknown> = {};
    for (const key of Object.keys(value as Record<string, unknown>).sort()) {
      const v = (value as Record<string, unknown>)[key];
      if (v === undefined || v === null || v === "") continue;
      out[key] = clean(v);
    }
    return out;
  }
  return value;
}

export function computeChartJSON(input: EngineInput): string {
  return JSON.stringify(clean(computeChart(input)));
}

export function lunarToSolarJSON(year: number, month: number, day: number, isLeapMonth: boolean): string {
  const solar = lunarToSolar(Number(year), Number(month), Number(day), Boolean(isLeapMonth));
  return JSON.stringify(solar);
}

const api = { computeChart, computeChartJSON, lunarToSolarJSON };
(globalThis as unknown as { XingxuEngine: typeof api }).XingxuEngine = api;
export default api;
