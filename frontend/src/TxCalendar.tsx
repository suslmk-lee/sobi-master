import { useEffect, useMemo, useState } from "react";
import { CalendarPlus, Pencil, TrainFront, Trash2 } from "lucide-react";
import { store } from "../wailsjs/go/models";
import { won } from "./lib";
import { holidaysOf } from "./components/ui/DateInput";

// 거래내역의 '달력' 보기. 지금 조회한 달의 거래(필터 그대로)를 날짜별로 모아 칸마다 수입·지출 합계를 보이고,
// 날짜를 누르면 옆 패널(DayPanel)에 그날 거래가 나온다. 거기서 바로 고치거나 지우거나 그날로 새로 등록한다.
// 할부도 지출 통계와 같이 산 날 전액으로 보인다.

const WD = ["일", "월", "화", "수", "목", "금", "토"];

type DayTotal = { income: number; expense: number; transfer: number; count: number };

function dayTotals(txs: store.Transaction[]): Map<string, DayTotal> {
  const out = new Map<string, DayTotal>();
  for (const t of txs) {
    const d = out.get(t.date) ?? { income: 0, expense: 0, transfer: 0, count: 0 };
    if (t.direction === "income") d.income += t.amount;
    else if (t.direction === "transfer") d.transfer += t.amount;
    else d.expense += t.amount;
    d.count++;
    out.set(t.date, d);
  }
  return out;
}

// 칸에 들어갈 짧은 금액: 1.5만 · 12만 · 1.2억 (정확한 금액은 칸 설명과 오른쪽 패널에)
function short(n: number): string {
  if (n >= 100_000_000) return `${(n / 100_000_000).toFixed(1).replace(/\.0$/, "")}억`;
  if (n >= 100_000) return `${Math.round(n / 10_000).toLocaleString("ko-KR")}만`;
  if (n >= 10_000) return `${(n / 10_000).toFixed(1).replace(/\.0$/, "")}만`;
  return n.toLocaleString("ko-KR");
}

export function dayLabel(date: string): string {
  const [y, m, d] = date.split("-").map(Number);
  return `${m}월 ${d}일 (${WD[new Date(y, m - 1, d).getDay()]})`;
}

// 교통카드 출퇴근: 날짜 → 출근함(true) / 일정과 달리 안 나감(false). 일정상 쉬는 날은 없음.
function commuteMarks(commute: store.CommuteCal[] | undefined): Map<string, boolean> {
  const out = new Map<string, boolean>();
  for (const c of commute ?? []) {
    for (const d of c.days ?? []) {
      if (d.commute) out.set(d.date, true);
      else if (d.override && !out.has(d.date)) out.set(d.date, false);
    }
  }
  return out;
}

export function TxCalendar({
  month,
  txs,
  selected,
  today,
  onSelect,
  commute,
}: {
  month: string; // "YYYY-MM"
  txs: store.Transaction[];
  selected: string | null;
  today: string;
  onSelect: (date: string) => void;
  commute?: store.CommuteCal[]; // 출퇴근 일정이 있는 교통카드(K-패스)의 이 달 출근일
}) {
  const marks = useMemo(() => commuteMarks(commute), [commute]);
  const [y, m] = month.split("-").map(Number);
  const days = new Date(y, m, 0).getDate();
  const offset = new Date(y, m - 1, 1).getDay();
  const totals = useMemo(() => dayTotals(txs), [txs]);
  const sum = useMemo(() => {
    let income = 0;
    let expense = 0;
    totals.forEach((v) => {
      income += v.income;
      expense += v.expense;
    });
    return { income, expense };
  }, [totals]);

  const [holidays, setHolidays] = useState<Record<string, string>>({});
  useEffect(() => {
    let alive = true;
    holidaysOf(y).then((h) => alive && setHolidays(h));
    return () => {
      alive = false;
    };
  }, [y]);

  const iso = (d: number) => `${month}-${String(d).padStart(2, "0")}`;

  return (
    <div>
      <div className="mb-3 flex flex-wrap items-baseline gap-x-5 gap-y-1 text-sm">
        <span className="text-zinc-400">
          수입 <strong className="num font-semibold text-emerald-300">{won(sum.income)}</strong>
        </span>
        <span className="text-zinc-400">
          지출 <strong className="num font-semibold text-rose-300">{won(sum.expense)}</strong>
        </span>
        <span className="text-zinc-400">
          차액{" "}
          <strong className={`num font-semibold ${sum.income - sum.expense >= 0 ? "text-zinc-100" : "text-rose-300"}`}>
            {won(sum.income - sum.expense)}
          </strong>
        </span>
        {(commute ?? []).map((c) => (
          <span key={c.subId} className="text-zinc-400" title={`${c.name} — 이 달 이용분은 다음 달 출금`}>
            <TrainFront className="mr-1 inline h-3.5 w-3.5 align-[-2px] text-sky-300" />
            출근 <strong className="num font-semibold text-zinc-100">{c.usage.days}일</strong> · 교통비 약{" "}
            <strong className="num font-semibold text-zinc-100">{won(c.usage.fare)}</strong>
          </span>
        ))}
      </div>
      <div className="mb-1 grid grid-cols-7 gap-1">
        {WD.map((w, i) => (
          <span
            key={w}
            className={`label-mono py-1 text-center ${i === 0 ? "!text-rose-400" : i === 6 ? "!text-sky-400" : ""}`}
          >
            {w}
          </span>
        ))}
      </div>
      <div className="grid grid-cols-7 gap-1">
        {Array.from({ length: offset }, (_, i) => (
          <span key={`b${i}`} />
        ))}
        {Array.from({ length: days }, (_, i) => {
          const d = i + 1;
          const date = iso(d);
          const wd = (offset + i) % 7;
          const t = totals.get(date);
          const holiday = holidays[date];
          const isSel = selected === date;
          const isToday = today === date;
          const numColor = wd === 0 || holiday ? "text-rose-400" : wd === 6 ? "text-sky-400" : "text-zinc-300";
          const mark = marks.get(date);
          const tip = [
            dayLabel(date),
            holiday,
            mark === true ? "출근" : mark === false ? "출근 안 함" : "",
            t?.income ? `수입 ${won(t.income)}` : "",
            t?.expense ? `지출 ${won(t.expense)}` : "",
            t?.transfer ? `이체 ${won(t.transfer)}` : "",
            t ? `${t.count}건` : "거래 없음",
          ]
            .filter(Boolean)
            .join(" · ");
          return (
            <button
              key={d}
              type="button"
              aria-pressed={isSel}
              title={tip}
              onClick={() => onSelect(date)}
              className={`flex min-h-[78px] flex-col items-stretch gap-0.5 rounded-lg border p-1.5 text-left transition-colors ${
                isSel
                  ? "border-mint-400/70 bg-mint-500/10"
                  : "border-transparent bg-white/[0.03] hover:bg-white/[0.07]"
              }`}
            >
              <span className="flex min-w-0 items-center gap-1">
                <span
                  className={`num text-[11px] font-medium ${
                    isToday ? "rounded-full bg-mint-400 px-1.5 text-ink-950" : numColor
                  }`}
                >
                  {d}
                </span>
                {holiday && (
                  <span className="truncate text-[9px] leading-none text-rose-400">
                    {holiday.replace(/\(.*\)/, "")}
                  </span>
                )}
                {mark !== undefined && (
                  <TrainFront
                    aria-label={mark ? "출근" : "출근 안 함"}
                    className={`ml-auto h-3 w-3 shrink-0 ${mark ? "text-sky-300" : "text-zinc-600 opacity-60"}`}
                  />
                )}
              </span>
              <span className="mt-auto flex flex-col items-end leading-tight">
                {t?.income ? <span className="num text-[11px] font-semibold text-emerald-300">+{short(t.income)}</span> : null}
                {t?.expense ? <span className="num text-[11px] font-semibold text-rose-300">−{short(t.expense)}</span> : null}
                {t && !t.income && !t.expense ? (
                  <span className="num text-[10px] text-sky-300">이체 {t.count}건</span>
                ) : null}
              </span>
            </button>
          );
        })}
      </div>
      <p className="mt-3 text-xs text-zinc-500">
        날짜를 누르면 그날 거래가 오른쪽에 나옵니다. 위 필터(검색·구분·귀속자 등)가 달력에도 그대로 걸립니다.
      </p>
    </div>
  );
}

const DIR_ORDER: Record<string, number> = { income: 0, expense: 1, transfer: 2 };
const AMT_STYLE: Record<string, { sign: string; cls: string }> = {
  income: { sign: "+", cls: "text-emerald-300" },
  expense: { sign: "−", cls: "text-rose-300" },
  transfer: { sign: "", cls: "text-sky-300" },
};

// "설날이라" / "추석 연휴라": 마지막 글자에 받침이 있으면 '이라'
function withIra(word: string): string {
  const c = word.charCodeAt(word.length - 1);
  const batchim = c >= 0xac00 && c <= 0xd7a3 && (c - 0xac00) % 28 !== 0;
  return word + (batchim ? "이라" : "라");
}

// 그날 출퇴근(교통카드마다 한 줄): 출근함 / 안 함을 바꾼다. 일정과 같아지면 예외가 지워진다.
function CommuteRow({
  cal,
  day,
  onSet,
}: {
  cal: store.CommuteCal;
  day: store.CommuteDay;
  onSet: (subId: number, date: string, state: string) => void;
}) {
  const basis = day.scheduled
    ? "출근 요일"
    : day.holiday
    ? `${withIra(day.holiday.replace(/\(.*\)/, "").trim())} 일정상 쉬는 날`
    : "출근 요일이 아님";
  const seg = (on: boolean, label: string) => (
    <button
      type="button"
      aria-pressed={day.commute === on}
      onClick={() => day.commute !== on && onSet(cal.subId, day.date, on ? "on" : "off")}
      className={`pill-item !px-2.5 !py-1 !text-xs ${day.commute === on ? "pill-item-active" : ""}`}
    >
      {label}
    </button>
  );
  return (
    <div className="surface-inset mb-3 rounded-xl px-3 py-2.5">
      <div className="flex items-center gap-2">
        <TrainFront className={`h-4 w-4 shrink-0 ${day.commute ? "text-sky-300" : "text-zinc-600"}`} />
        <span className="min-w-0 flex-1 truncate text-sm text-zinc-200">
          {cal.name} 출퇴근
          {day.commute && <span className="num ml-1.5 text-xs text-zinc-400">{won(cal.dailyFare)}</span>}
        </span>
        <div className="glass-pill inline-flex shrink-0 p-0.5" role="group" aria-label="출퇴근">
          {seg(true, "출근")}
          {seg(false, "안 함")}
        </div>
      </div>
      <p className="mt-1 text-[11px] leading-relaxed text-zinc-500">
        {basis}
        {day.override && (
          <>
            {" · "}
            <span className="text-amber-300">직접 바꾼 날</span>{" "}
            <button type="button" className="underline hover:text-zinc-300" onClick={() => onSet(cal.subId, day.date, "auto")}>
              일정대로
            </button>
          </>
        )}
        {cal.confirmed && " · 이 달 교통비는 실제 금액으로 확정돼 바꿔도 금액은 그대로입니다"}
      </p>
    </div>
  );
}

export function DayPanel({
  date,
  txs,
  onAdd,
  onEdit,
  onDelete,
  commute,
  onCommute,
}: {
  date: string | null;
  txs: store.Transaction[];
  onAdd: (date: string) => void;
  onEdit: (t: store.Transaction) => void;
  onDelete: (t: store.Transaction) => void;
  commute?: store.CommuteCal[];
  onCommute?: (subId: number, date: string, state: string) => void;
}) {
  if (!date) {
    return (
      <p className="py-10 text-center text-sm text-zinc-500">
        달력에서 날짜를 누르면 그날 수입·지출이 여기에 나옵니다.
      </p>
    );
  }
  const list = txs
    .filter((t) => t.date === date)
    .sort((a, b) => (DIR_ORDER[a.direction] ?? 1) - (DIR_ORDER[b.direction] ?? 1) || b.amount - a.amount);
  const income = list.filter((t) => t.direction === "income").reduce((s, t) => s + t.amount, 0);
  const expense = list.filter((t) => t.direction === "expense").reduce((s, t) => s + t.amount, 0);

  return (
    <div>
      <div className="mb-3 flex items-center justify-between gap-2">
        <h3 className="section-title">{dayLabel(date)}</h3>
        <button type="button" className="btn-primary !px-3 !py-1.5 !text-xs" onClick={() => onAdd(date)}>
          <CalendarPlus className="h-3.5 w-3.5" />
          이 날 거래 등록
        </button>
      </div>
      {onCommute &&
        (commute ?? []).map((c) => {
          const day = (c.days ?? []).find((d) => d.date === date);
          return day ? <CommuteRow key={c.subId} cal={c} day={day} onSet={onCommute} /> : null;
        })}
      {list.length > 0 && (
        <p className="mb-2 flex flex-wrap gap-x-4 text-xs text-zinc-400">
          {income > 0 && (
            <span>
              수입 <span className="num font-medium text-emerald-300">{won(income)}</span>
            </span>
          )}
          {expense > 0 && (
            <span>
              지출 <span className="num font-medium text-rose-300">{won(expense)}</span>
            </span>
          )}
          <span className="num">{list.length}건</span>
        </p>
      )}
      {list.length === 0 ? (
        <p className="py-8 text-center text-sm text-zinc-500">이 날 거래가 없습니다.</p>
      ) : (
        <ul className="divide-y divide-white/[0.06]">
          {list.map((t) => {
            const st = AMT_STYLE[t.direction] ?? AMT_STYLE.expense;
            const meta = [t.categoryName || "미분류", t.memberName, t.paymentMethodName].filter(Boolean).join(" · ");
            return (
              <li key={t.id} className="group flex items-start gap-2 py-2.5">
                <button
                  type="button"
                  className="min-w-0 flex-1 text-left"
                  onClick={() => onEdit(t)}
                  title="눌러서 수정"
                >
                  <span className="flex flex-wrap items-center gap-1.5 text-sm text-zinc-100">
                    <span className="truncate">{t.merchant || "(내용 없음)"}</span>
                    {t.installmentMonths > 0 && (
                      <span className="badge bg-orange-500/10 text-orange-300">할부 {t.installmentMonths}개월</span>
                    )}
                    {t.direction === "transfer" && <span className="badge bg-sky-500/10 text-sky-300">이체</span>}
                  </span>
                  <span className={`mt-0.5 block truncate text-xs ${t.categoryId ? "text-zinc-500" : "text-amber-300"}`}>
                    {meta}
                  </span>
                  {t.memo && <span className="block truncate text-xs text-zinc-500">{t.memo}</span>}
                </button>
                <span className={`num shrink-0 pt-0.5 text-sm font-medium ${st.cls}`}>
                  {st.sign}
                  {won(t.amount)}
                </span>
                <span className="flex shrink-0 gap-1">
                  <button type="button" className="btn-icon !h-7 !w-7" onClick={() => onEdit(t)} title="수정" aria-label="수정">
                    <Pencil className="h-3.5 w-3.5" />
                  </button>
                  <button
                    type="button"
                    className="btn-icon !h-7 !w-7 hover:!border-rose-400/30 hover:!text-rose-300"
                    onClick={() => onDelete(t)}
                    title="삭제"
                    aria-label="삭제"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </span>
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}
