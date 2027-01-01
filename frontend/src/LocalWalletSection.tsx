import { FormEvent, useCallback, useEffect, useState } from "react";
import {
  AdjustWallet,
  DeleteLocalWallet,
  DeleteWalletEntry,
  GetWalletEntries,
  ListLocalWallets,
  ListTransactions,
  SaveLocalWallet,
  SaveWalletCharge,
} from "../wailsjs/go/main/App";
import { store } from "../wailsjs/go/models";
import { History, MapPin, Pencil, Plus, PlusCircle, Scale, Trash2 } from "lucide-react";
import IconTile from "./components/ui/IconTile";
import Modal, { Field } from "./components/ui/Modal";
import CountUp from "./components/CountUp";
import DateInput from "./components/ui/DateInput";
import { useConfirm } from "./ConfirmModal";
import { bpToInput, formatAmount, parseAmount, pctToBp, today, won } from "./lib";

const amountText = (n: number) => (n ? formatAmount(String(n)) : "");

// 그 날짜 달의 할인율 (store LocalWallet.RateFor 와 같은 규칙)
const rateFor = (w: store.LocalWallet, date: string) =>
  w.holidayMonths.split(",").includes(date.slice(0, 7)) ? w.holidayRateBp : w.rateBp;

function Buttons({ busy, label, onClose }: { busy: boolean; label: string; onClose: () => void }) {
  return (
    <div className="mt-4 flex justify-end gap-2">
      <button type="button" className="btn-ghost" onClick={onClose}>취소</button>
      <button type="submit" className="btn-primary" disabled={busy}>{label}</button>
    </div>
  );
}

// 저장 버튼의 공통 흐름: 실패하면 문구를 보여 주고, 되면 닫는다.
function useSave(onSaved: () => void, onClose: () => void) {
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const run = async (e: FormEvent, fn: () => Promise<unknown>) => {
    e.preventDefault();
    setErr("");
    setBusy(true);
    try {
      await fn();
      onSaved();
      onClose();
    } catch (e: any) {
      setErr(String(e));
    } finally {
      setBusy(false);
    }
  };
  return { err, busy, run };
}

type FormProps = { onClose: () => void; onSaved: () => void };

// ---------- 추가/수정 ----------
function WalletForm({ wallet, onClose, onSaved }: FormProps & { wallet: store.LocalWallet | null }) {
  // 새로 만들 때는 김포페이 2027년 기준을 채워 둔다 (설 2/7, 추석 9/15)
  const [f, setF] = useState(() => ({
    name: wallet?.name ?? "김포페이",
    rate: bpToInput(wallet?.rateBp ?? 800),
    holidayRate: bpToInput(wallet?.holidayRateBp ?? 1500),
    holidayMonths: wallet?.holidayMonths ?? "2027-02,2027-09",
    monthly: amountText(wallet?.monthlyLimit ?? 500000),
    hold: amountText(wallet?.holdLimit ?? 1000000),
    opening: amountText(wallet?.openingBalance ?? 0),
    openingDate: wallet?.openingDate ?? today(),
    active: wallet?.active ?? true,
  }));
  const { err, busy, run } = useSave(onSaved, onClose);
  const set = (p: Partial<typeof f>) => setF((prev) => ({ ...prev, ...p }));
  const submit = (e: FormEvent) =>
    run(e, () =>
      SaveLocalWallet(
        new store.LocalWallet({
          id: wallet?.id ?? 0,
          name: f.name,
          rateBp: pctToBp(f.rate),
          holidayRateBp: pctToBp(f.holidayRate),
          holidayMonths: f.holidayMonths,
          monthlyLimit: parseAmount(f.monthly) || 0,
          holdLimit: parseAmount(f.hold) || 0,
          openingBalance: parseAmount(f.opening) || 0,
          openingDate: f.openingDate || today(),
          active: f.active,
        })
      )
    );
  const pct = (key: "rate" | "holidayRate") => (
    <input className="input-field num" inputMode="decimal" value={f[key]} onChange={(e) => set({ [key]: e.target.value })} />
  );
  const money = (key: "monthly" | "hold" | "opening", placeholder: string) => (
    <input
      className="input-field num"
      inputMode="numeric"
      placeholder={placeholder}
      value={f[key]}
      onChange={(e) => set({ [key]: formatAmount(e.target.value) })}
    />
  );
  return (
    <Modal title={wallet ? "지역화폐 수정" : "지역화폐 추가"} icon={MapPin} onClose={onClose} onSubmit={submit}>
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
        <Field label="이름" className="sm:col-span-2">
          <input className="input-field" value={f.name} autoFocus onChange={(e) => set({ name: e.target.value })} />
          {!wallet && <span className="label-mono mt-1 block whitespace-normal">같은 이름의 결제수단이 함께 만들어집니다</span>}
        </Field>
        <Field label="평소 할인율 (%)">{pct("rate")}</Field>
        <Field label="명절 할인율 (%)">{pct("holidayRate")}</Field>
        <Field label="명절 할인율을 쓰는 달" className="sm:col-span-2">
          <input className="input-field num" placeholder="2027-02,2027-09" value={f.holidayMonths} onChange={(e) => set({ holidayMonths: e.target.value })} />
          <span className="label-mono mt-1 block whitespace-normal">쉼표로 나눠 적습니다. 지자체가 기간을 공지하면 맞춰 고치세요</span>
        </Field>
        <Field label="월 충전 한도">{money("monthly", "없음")}</Field>
        <Field label="보유 한도">{money("hold", "없음")}</Field>
        <Field label="처음 잔액">
          {money("opening", "0")}
          <span className="label-mono mt-1 block whitespace-normal">기준일의 충전·사용을 하기 전 잔액</span>
        </Field>
        <Field label="기준일">
          <DateInput value={f.openingDate} onChange={(v) => set({ openingDate: v })} />
        </Field>
        <label className="flex items-center gap-2 text-sm text-zinc-300 sm:col-span-2">
          <input type="checkbox" checked={f.active} onChange={(e) => set({ active: e.target.checked })} />
          사용 중
        </label>
      </div>
      <p className="surface-inset mt-4 rounded-xl p-3 text-xs text-zinc-400">
        충전은 지출로 잡지 않고, 낸 돈만 생활비 통장에서 빠집니다. 쓸 때 거래 등록에서 결제수단을 이 지역화폐로 고르면 그 카테고리의 지출이 되고 잔액이 줄어듭니다.
      </p>
      {err && <p className="mt-3 text-sm text-rose-300">{err}</p>}
      <Buttons busy={busy} label={wallet ? "저장" : "추가"} onClose={onClose} />
    </Modal>
  );
}

// ---------- 충전 ----------
function ChargeForm({ status: s, entry, onClose, onSaved }: FormProps & { status: store.WalletStatus; entry: store.WalletEntry | null }) {
  const w = s.wallet;
  const [date, setDate] = useState(entry?.date ?? today());
  const [amount, setAmount] = useState(amountText(entry?.amount ?? s.suggest));
  const [paid, setPaid] = useState(entry ? formatAmount(String(entry.paid)) : null); // null = 할인율로 계산
  const { err, busy, run } = useSave(onSaved, onClose);
  const amountN = parseAmount(amount) || 0;
  const auto = amountN - Math.round((amountN * rateFor(w, date)) / 10000);
  const paidN = paid === null ? auto : parseAmount(paid) || 0;
  const over = !entry && date.slice(0, 7) === today().slice(0, 7) && s.room >= 0 && amountN > s.room;
  return (
    <Modal
      title={`${w.name} · ${entry ? "충전 수정" : "충전"}`}
      icon={PlusCircle}
      onClose={onClose}
      onSubmit={(e) => run(e, () => SaveWalletCharge(new store.WalletEntry({ id: entry?.id ?? 0, walletId: w.id, date, amount: amountN, paid: paidN, memo: entry?.memo ?? "" })))}
    >
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
        <Field label="날짜" className="sm:col-span-2">
          <DateInput value={date} onChange={setDate} />
        </Field>
        <Field label="충전액 (지갑에 들어온 돈)">
          <input className="input-field num" inputMode="numeric" autoFocus value={amount} onChange={(e) => { setAmount(formatAmount(e.target.value)); setPaid(null); }} />
        </Field>
        <Field label="낸 돈 (통장에서 빠진 돈)">
          <input className="input-field num" inputMode="numeric" value={paid ?? amountText(auto)} onChange={(e) => setPaid(formatAmount(e.target.value))} />
        </Field>
      </div>
      <p className="mt-3 text-sm text-zinc-300">
        할인율 <span className="num">{bpToInput(rateFor(w, date))}%</span> · 아낀 돈{" "}
        <span className="num text-emerald-300">{won(amountN - paidN)}</span>
      </p>
      {over && <p className="mt-2 text-sm text-amber-300">지금 충전할 수 있는 금액({won(s.room)})보다 많습니다. 기록은 할 수 있습니다.</p>}
      {err && <p className="mt-3 text-sm text-rose-300">{err}</p>}
      <Buttons busy={busy} label="저장" onClose={onClose} />
    </Modal>
  );
}

// ---------- 잔액 맞추기 ----------
function AdjustForm({ status: s, onClose, onSaved }: FormProps & { status: store.WalletStatus }) {
  const [v, setV] = useState(formatAmount(String(Math.max(0, s.balance))));
  const { err, busy, run } = useSave(onSaved, onClose);
  const diff = (parseAmount(v) || 0) - s.balance;
  return (
    <Modal title={`${s.wallet.name} · 잔액 맞추기`} icon={Scale} onClose={onClose} onSubmit={(e) => run(e, () => AdjustWallet(s.wallet.id, parseAmount(v) || 0))}>
      <Field label="앱에 보이는 실제 잔액">
        <input className="input-field num" inputMode="numeric" autoFocus value={v} onChange={(e) => setV(formatAmount(e.target.value))} />
      </Field>
      <p className="mt-3 text-sm text-zinc-300">
        기록한 잔액 <span className="num">{won(s.balance)}</span> · 차이 <span className="num">{diff > 0 ? "+" : ""}{won(diff)}</span>
      </p>
      <p className="label-mono mt-1 whitespace-normal">차이는 지출로 잡지 않습니다. 빠뜨린 결제가 있으면 거래로 등록하는 편이 정확합니다</p>
      {err && <p className="mt-3 text-sm text-rose-300">{err}</p>}
      <Buttons busy={busy} label="맞추기" onClose={onClose} />
    </Modal>
  );
}

// ---------- 내역 ----------
type Row = { key: string; date: string; label: string; note: string; amount: number; entry?: store.WalletEntry };

function HistoryModal({ status: s, onClose, onChanged, onEdit }: { status: store.WalletStatus; onClose: () => void; onChanged: () => void; onEdit: (e: store.WalletEntry) => void }) {
  const w = s.wallet;
  const [rows, setRows] = useState<Row[] | null>(null);
  const [err, setErr] = useState("");
  const load = useCallback(async () => {
    try {
      const [entries, txs] = await Promise.all([
        GetWalletEntries(w.id),
        ListTransactions(new store.TxFilter({ from: w.openingDate, to: "9999-12-31", paymentMethodId: w.paymentMethodId, direction: "expense" })),
      ]);
      const list: Row[] = [
        ...(entries ?? []).map((e) => ({
          key: `e${e.id}`,
          date: e.date,
          label: e.kind === "charge" ? "충전" : "잔액 맞추기",
          note: e.kind === "charge" ? `낸 돈 ${won(e.paid)} · ${won(e.amount - e.paid)} 아낌` : "",
          amount: e.amount,
          entry: e,
        })),
        ...(txs ?? []).map((t) => ({ key: `t${t.id}`, date: t.date, label: t.merchant || "사용", note: t.categoryName || "미분류", amount: -t.amount })),
      ];
      setRows(list.sort((a, b) => b.date.localeCompare(a.date)));
    } catch (e: any) {
      setErr(String(e));
    }
  }, [w.id, w.openingDate, w.paymentMethodId]);
  useEffect(() => {
    load();
  }, [load]);
  const del = async (id: number) => {
    try {
      await DeleteWalletEntry(id);
      await load();
      onChanged();
    } catch (e: any) {
      setErr(String(e));
    }
  };
  return (
    <Modal title={`${w.name} · 내역`} icon={History} onClose={onClose}>
      {err && <p className="mb-2 text-sm text-rose-300">{err}</p>}
      {!rows && !err && <p className="label-mono">불러오는 중…</p>}
      {rows?.length === 0 && <p className="label-mono">아직 내역이 없습니다.</p>}
      <ul className="space-y-1.5">
        {rows?.map((r) => (
          <li key={r.key} className="surface-inset flex items-center justify-between gap-3 rounded-xl px-3 py-2">
            <div className="min-w-0">
              <p className="truncate text-sm text-white"><span className="num mr-2 text-zinc-400">{r.date}</span>{r.label}</p>
              {r.note && <p className="label-mono mt-0.5 truncate">{r.note}</p>}
            </div>
            <div className="flex shrink-0 items-center gap-1">
              <span className={`num mr-1 text-sm font-semibold ${r.amount >= 0 ? "text-emerald-300" : "text-zinc-200"}`}>{r.amount > 0 ? "+" : ""}{won(r.amount)}</span>
              {r.entry?.kind === "charge" && (
                <button type="button" className="btn-icon" title="수정" aria-label="수정" onClick={() => onEdit(r.entry!)}><Pencil className="h-4 w-4" /></button>
              )}
              {r.entry && (
                <button type="button" className="btn-icon hover:!text-rose-300" title="삭제" aria-label="삭제" onClick={() => del(r.entry!.id)}><Trash2 className="h-4 w-4" /></button>
              )}
            </div>
          </li>
        ))}
      </ul>
    </Modal>
  );
}

// ---------- 지갑 한 장 ----------
export function WalletCard({ status: s, onOpen, onDelete }: { status: store.WalletStatus; onOpen: (t: "form" | "charge" | "adjust" | "history") => void; onDelete: () => void }) {
  const w = s.wallet;
  const places = s.places ?? [];
  const missed = places.filter((p) => p.other > 0);
  const missedSum = missed.reduce((n, p) => n + p.other, 0);
  const used = w.monthlyLimit > 0 ? Math.min(100, (s.chargedMonth / w.monthlyLimit) * 100) : 0;
  const saving = (n: number) => Math.round((n * s.rateBp) / 10000);
  return (
    <div className={`surface p-5 ${w.active ? "" : "opacity-60"}`}>
      <div className="flex items-start justify-between gap-2">
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <strong className="truncate text-sm font-semibold text-white">{w.name}</strong>
          <span className="chip">이번 달 할인 <span className="num">{bpToInput(s.rateBp)}%</span></span>
          {!w.active && <span className="badge bg-white/[0.06] text-zinc-300">사용 종료</span>}
        </div>
        <div className="flex shrink-0 gap-1">
          <button className="btn-icon" title="수정" aria-label="수정" onClick={() => onOpen("form")}><Pencil className="h-4 w-4" /></button>
          <button className="btn-icon hover:!text-rose-300" title="삭제" aria-label="삭제" onClick={onDelete}><Trash2 className="h-4 w-4" /></button>
        </div>
      </div>
      <div className="mt-4 grid gap-5 lg:grid-cols-3">
        <div>
          <div className="label-mono">잔액</div>
          <CountUp value={s.balance} format={won} className={`num text-2xl font-semibold ${s.balance < 0 ? "text-rose-300" : "text-white"}`} />
          <p className="mt-1 text-xs text-zinc-400">이번 달 <span className="num">{won(s.spentMonth)}</span> 씀</p>
          <div className="mt-4 flex flex-wrap gap-2">
            <button className="btn-primary" onClick={() => onOpen("charge")}><PlusCircle className="h-4 w-4" />충전</button>
            <button className="btn-ghost" onClick={() => onOpen("history")}><History className="h-4 w-4" />내역</button>
            <button className="btn-ghost" onClick={() => onOpen("adjust")}><Scale className="h-4 w-4" />맞추기</button>
          </div>
        </div>
        <div>
          <div className="label-mono">아낀 돈</div>
          <p className="num text-2xl font-semibold text-emerald-300">{won(s.savedYear)}</p>
          <p className="mt-1 text-xs text-zinc-400">올해 합계 · 이번 달 <span className="num">{won(s.savedMonth)}</span></p>
          {w.monthlyLimit > 0 && (
            <div className="mt-4">
              <div className="flex justify-between text-xs text-zinc-400">
                <span>이번 달 충전</span>
                <span className="num">{won(s.chargedMonth)} / {won(w.monthlyLimit)}</span>
              </div>
              <div className="mt-1.5 h-1.5 overflow-hidden rounded-full bg-white/[0.06]">
                <div className="h-full rounded-full bg-emerald-400" style={{ width: `${used}%` }} />
              </div>
            </div>
          )}
        </div>
        <div className="space-y-2 text-sm text-zinc-300">
          <div className="label-mono">활용</div>
          {s.room === 0 && <p>지금은 더 충전할 수 없습니다 (한도를 다 썼습니다).</p>}
          {s.suggest > 0 ? (
            <p>
              <span className="num font-semibold text-white">{won(s.suggest)}</span> 더 충전하면{" "}
              <span className="num text-emerald-300">{won(saving(s.suggest))}</span>을 아낍니다.
            </p>
          ) : (
            s.room > 0 && <p>이번에 <span className="num">{won(s.room)}</span>까지 더 충전할 수 있습니다{s.usual > 0 && ". 평소 쓰는 만큼은 이미 들어 있습니다"}.</p>
          )}
          {s.usual > 0 && (
            <p className="text-xs text-zinc-400">{w.name} 쓰는 가게에서 한 달 평균 <span className="num">{won(s.usual)}</span> 씁니다 (지난 석 달).</p>
          )}
          {missedSum > 0 && (
            <p className="text-xs text-amber-300">
              석 달 동안 <span className="num">{won(missedSum)}</span>은 다른 결제수단으로 냈습니다: {missed.slice(0, 3).map((p) => p.merchant).join(", ")}
              {missed.length > 3 && ` 외 ${missed.length - 3}곳`}
            </p>
          )}
        </div>
      </div>
    </div>
  );
}

// ---------- 섹션 ----------
type ModalState = { t: "form" | "charge" | "adjust" | "history"; id: number; entry?: store.WalletEntry } | null;

/** onPmsChanged: 지역화폐를 만들면 결제수단이 생기므로 목록을 다시 읽게 한다. */
export default function LocalWalletSection({ onPmsChanged }: { onPmsChanged: () => void }) {
  const [list, setList] = useState<store.WalletStatus[] | null>(null);
  const [err, setErr] = useState("");
  const [modal, setModal] = useState<ModalState>(null);
  const [confirm, confirmUI] = useConfirm();
  const load = useCallback(async () => {
    try {
      setList((await ListLocalWallets()) ?? []);
      setErr("");
    } catch (e: any) {
      setErr(String(e));
    }
  }, []);
  useEffect(() => {
    load();
  }, [load]);
  const close = useCallback(() => setModal(null), []);
  const remove = async (s: store.WalletStatus) => {
    if (!(await confirm({
      title: `"${s.wallet.name}" 지역화폐를 삭제할까요?`,
      danger: true,
      confirmLabel: "삭제",
      message: "충전 기록이 지워지고 되돌릴 수 없습니다. 이 지역화폐로 쓴 거래와 결제수단은 남고, 그 거래는 생활비 통장에서 나간 돈으로 계산됩니다.",
    }))) return;
    try {
      await DeleteLocalWallet(s.wallet.id);
      load();
    } catch (e: any) {
      setErr(String(e));
    }
  };
  const cur = list?.find((s) => s.wallet.id === modal?.id);
  return (
    <div className="space-y-3">
      {confirmUI}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex min-w-0 items-center gap-3">
          <IconTile icon={MapPin} tone="mint" />
          <h3 className="section-title">지역화폐</h3>
        </div>
        <button className="btn-primary" onClick={() => setModal({ t: "form", id: 0 })}><Plus className="h-4 w-4" />지역화폐 추가</button>
      </div>
      {err && <p className="text-sm text-rose-300">{err}</p>}
      {!list && !err && <p className="label-mono">불러오는 중…</p>}
      {list?.length === 0 && <p className="label-mono whitespace-normal">김포페이처럼 할인받아 충전해 쓰는 지역화폐의 잔액과 아낀 돈을 관리합니다.</p>}
      {list?.map((s) => (
        <WalletCard key={s.wallet.id} status={s} onOpen={(t) => setModal({ t, id: s.wallet.id })} onDelete={() => remove(s)} />
      ))}
      {modal?.t === "form" && <WalletForm wallet={cur?.wallet ?? null} onClose={close} onSaved={() => { load(); onPmsChanged(); }} />}
      {modal?.t === "charge" && cur && <ChargeForm status={cur} entry={modal.entry ?? null} onClose={close} onSaved={load} />}
      {modal?.t === "adjust" && cur && <AdjustForm status={cur} onClose={close} onSaved={load} />}
      {modal?.t === "history" && cur && (
        <HistoryModal status={cur} onClose={close} onChanged={load} onEdit={(entry) => setModal({ t: "charge", id: cur.wallet.id, entry })} />
      )}
    </div>
  );
}
