import { store } from "../wailsjs/go/models";
import { won } from "./lib";

// 카드 할부 입력(거래 등록·수정 공용). 지출 + 카드 결제일 때만 보인다.
// 지출 통계에는 산 날 전액이 들어가고, 카드값(자금 계획)만 회차별로 나뉜다.

export const INSTALLMENT_CHOICES = [2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 18, 24, 36];

export type InstallmentForm = { months: string; rate: string }; // months "0" = 일시불, rate "%"(빈 값 = 무이자)

export const EMPTY_INSTALLMENT: InstallmentForm = { months: "0", rate: "" };

export const installmentFormOf = (t: store.Transaction): InstallmentForm => ({
  months: String(t.installmentMonths || 0),
  rate: t.installmentRateBp ? String(t.installmentRateBp / 100) : "",
});

// 저장할 값. 할부가 아니면(일시불·카드 아님·지출 아님) 둘 다 0.
export function installmentValues(f: InstallmentForm, applies: boolean) {
  const months = applies ? Number(f.months) || 0 : 0;
  const pct = parseFloat(f.rate.replace(",", "."));
  const rateBp = months > 0 && pct > 0 ? Math.round(pct * 100) : 0;
  return { installmentMonths: months, installmentRateBp: rateBp };
}

// 지출이고 결제수단이 카드일 때만 할부를 고를 수 있다.
export const installmentApplies = (refs: { paymentMethods: store.PaymentMethod[] }, direction: string, pmId: string) =>
  direction === "expense" && refs.paymentMethods.find((p) => String(p.id) === pmId)?.type === "card";

// 회차별 청구액 — 백엔드(installmentAmounts)와 같은 계산: 원금 끝전은 1회차, 수수료는 남은 원금 × 연율 ÷ 12.
export function installmentAmounts(amount: number, months: number, rateBp: number): number[] {
  if (months < 2 || amount <= 0) return [amount];
  const base = Math.floor(amount / months);
  const out: number[] = [];
  let remaining = amount;
  for (let k = 0; k < months; k++) {
    const principal = k === 0 ? base + (amount % months) : base;
    out.push(principal + Math.floor((remaining * rateBp) / 120000));
    remaining -= principal;
  }
  return out;
}

export default function InstallmentFields({
  value,
  onChange,
  amount,
  labeled,
  className = "",
}: {
  value: InstallmentForm;
  onChange: (v: InstallmentForm) => void;
  amount: number; // 지금 입력된 금액(미리보기용)
  labeled?: boolean; // 수정 창처럼 칸 위에 이름표를 붙일 때
  className?: string;
}) {
  const months = Number(value.months) || 0;
  const { installmentRateBp } = installmentValues(value, true);
  const parts = months > 0 && amount > 0 ? installmentAmounts(amount, months, installmentRateBp) : [];
  const fee = parts.reduce((s, v) => s + v, 0) - amount;

  const select = (
    <select
      className="input-field"
      aria-label="할부"
      value={value.months}
      onChange={(e) => onChange({ ...value, months: e.target.value })}
    >
      <option value="0">일시불</option>
      {INSTALLMENT_CHOICES.map((n) => (
        <option key={n} value={n}>{n}개월 할부</option>
      ))}
    </select>
  );
  const rate = (
    <input
      type="text"
      inputMode="decimal"
      className="input-field num"
      aria-label="연 할부 수수료율 (%)"
      placeholder="무이자"
      value={value.rate}
      disabled={months === 0}
      onChange={(e) => onChange({ ...value, rate: e.target.value.replace(/[^0-9.,]/g, "") })}
    />
  );

  return (
    <div className={className}>
      <div className="grid grid-cols-2 gap-3">
        {labeled ? (
          <>
            <label className="block">
              <span className="field-label">할부</span>
              {select}
            </label>
            <label className="block">
              <span className="field-label">연 수수료율 (%)</span>
              {rate}
            </label>
          </>
        ) : (
          <>
            {select}
            {rate}
          </>
        )}
      </div>
      {parts.length > 1 && (
        <p className="mt-1.5 text-xs text-zinc-400">
          카드값은 <span className="num">{parts.length}</span>번에 나눠 청구됩니다 · 1회차{" "}
          <span className="num text-zinc-200">{won(parts[0])}</span>
          {" "}· 이후 매달 약 <span className="num text-zinc-200">{won(parts[1])}</span>
          {fee > 0 && (
            <>
              {" "}· 수수료 약 <span className="num text-amber-300">{won(fee)}</span>
            </>
          )}
          <span className="text-zinc-500"> · 지출 통계에는 산 날 전액이 들어갑니다</span>
        </p>
      )}
    </div>
  );
}
