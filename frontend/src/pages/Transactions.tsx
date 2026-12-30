import {
  FormEvent,
  KeyboardEvent as ReactKeyboardEvent,
  useCallback,
  useEffect,
  useRef,
  useState,
} from "react";
import {
  AddTransaction,
  ApplyRulesToUnclassified,
  BatchClassify,
  BatchDelete,
  BatchSetExcludePerf,
  CanUndo,
  DeleteTransaction,
  ExportCSV,
  GetMerchantSuggestions,
  ListTransactions,
  UndoDelete,
  GetCommuteCalendar,
  SetCommuteDay,
} from "../../wailsjs/go/main/App";
import { store } from "../../wailsjs/go/models";
import {
  categoryOptions,
  DIRECTION_LABEL,
  memberForCategory,
  formatAmount,
  isClosed,
  methodLabel,
  openMethods,
  parseAmount,
  Refs,
  today,
  won,
} from "../lib";
import { useConfirm } from "../ConfirmModal";
import EditModal from "../EditModal";
import SubscribeModal from "../SubscribeModal";
import MonthPicker from "../MonthPicker";
import PmChip from "../PmChip";
import { TableSkeleton } from "../Skeleton";
import { CalendarDays, CheckCircle2, Download, List, Pencil, PiggyBank, Plus, PlusCircle, Receipt, Repeat, RotateCcw, Search, Ticket, TrainFront, Trash2, Undo2, Users, Wand2, X } from "lucide-react";
import { DayPanel, TxCalendar } from "../TxCalendar";

const VIEW_KEY = "sobi.tx.view";
import { BasketSpendModal } from "./BasketsPage";
import Portal from "../components/ui/Portal";
import IconTile from "../components/ui/IconTile";
import DateInput from "../components/ui/DateInput";
import InstallmentFields, { EMPTY_INSTALLMENT, installmentApplies, installmentValues } from "../InstallmentFields";
import { useLatest } from "../screenCache";

const EMPTY_FORM = {
  date: "", // 폼을 열 때 오늘(또는 달력에서 고른 날)로 채운다
  direction: "expense",
  amount: "",
  merchant: "",
  memo: "",
  memberId: "",
  categoryId: "",
  paymentMethodId: "",
  excludePerf: false,
};

// 수동 등록 폼: 현금 지출, 회비, 경조사처럼 내역서에 안 잡히는 거래를 직접 입력한다.
// 수동 등록 팝업. 금액만 바꿔 연달아 넣는 경우가 많아 등록 후에도 닫지 않고 금액만 비운다.
// 닫기: Esc · 바깥 클릭 · X (자동완성 목록이 떠 있을 때 Esc 는 목록만 닫는다)
function ManualForm({
  refs,
  initialDate,
  onAdded,
  onClose,
}: {
  refs: Refs;
  initialDate?: string; // 달력에서 날짜를 골라 열면 그 날
  onAdded: () => void;
  onClose: () => void;
}) {
  const [f, setF] = useState({ ...EMPTY_FORM, date: initialDate || today() });
  const [inst, setInst] = useState(EMPTY_INSTALLMENT);
  const instOn = installmentApplies(refs, f.direction, f.paymentMethodId);
  const [err, setErr] = useState("");
  const [done, setDone] = useState(""); // 방금 등록한 거래 요약
  const amountRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    amountRef.current?.focus();
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  // 내용(가맹점) 자동완성
  const [sug, setSug] = useState<store.MerchantSuggestion[]>([]);
  const [showSug, setShowSug] = useState(false);
  // 키보드로 짚고 있는 항목(-1 = 없음). 위/아래 키로 옮기고 Enter 로 고른다.
  const [activeSug, setActiveSug] = useState(-1);
  const sugTimer = useRef<ReturnType<typeof setTimeout>>();
  const sugListRef = useRef<HTMLUListElement>(null);

  // 키보드로 목록 밖으로 나가면 그 항목이 보이도록 스크롤한다.
  useEffect(() => {
    if (activeSug < 0 || !sugListRef.current) return;
    const el = sugListRef.current.children[activeSug] as HTMLElement | undefined;
    el?.scrollIntoView({ block: "nearest" });
  }, [activeSug]);

  // 귀속자 목록이 로드되면 "아빠"를 기본 선택해 둔다.
  const dadId = refs.members.find((m) => m.name === "아빠")?.id;
  useEffect(() => {
    if (dadId) {
      setF((prev) => (prev.memberId ? prev : { ...prev, memberId: String(dadId) }));
    }
  }, [dadId]);

  // 내용 입력 시 과거 가맹점 자동완성을 250ms 디바운스로 조회
  const onMerchant = (v: string) => {
    setF((prev) => ({ ...prev, merchant: v }));
    clearTimeout(sugTimer.current);
    setActiveSug(-1);
    if (v.trim().length < 1) {
      setSug([]);
      setShowSug(false);
      return;
    }
    sugTimer.current = setTimeout(async () => {
      try {
        const list = await GetMerchantSuggestions(v.trim());
        setSug(list);
        setShowSug(list.length > 0);
        setActiveSug(-1); // 목록이 바뀌면 짚고 있던 위치는 버린다
      } catch {
        setSug([]);
        setShowSug(false);
      }
    }, 250);
  };

  const closeSug = () => {
    setShowSug(false);
    setActiveSug(-1);
  };

  // 자동완성 키보드 조작: ↓/↑ 이동(양끝에서 순환), Enter 선택, Esc 닫기.
  // 목록이 떠 있어도 짚은 항목이 없으면 Enter 는 평소대로 폼 제출로 넘긴다.
  const onMerchantKey = (e: ReactKeyboardEvent<HTMLInputElement>) => {
    if (e.key === "Escape") {
      if (showSug) {
        e.preventDefault();
        e.stopPropagation(); // 팝업 닫기(Esc)까지 가지 않게
        closeSug();
      }
      return;
    }
    if (e.key === "Tab") {
      closeSug();
      return;
    }
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      if (sug.length === 0) return;
      e.preventDefault(); // 커서가 입력칸 끝으로 튀지 않게
      if (!showSug) {
        // 닫아 둔 목록은 ↓ 로 다시 연다
        setShowSug(true);
        setActiveSug(e.key === "ArrowDown" ? 0 : sug.length - 1);
        return;
      }
      setActiveSug((i) => {
        if (e.key === "ArrowDown") return i + 1 >= sug.length ? 0 : i + 1;
        return i <= 0 ? sug.length - 1 : i - 1;
      });
      return;
    }
    if (e.key === "Enter" && showSug && activeSug >= 0 && activeSug < sug.length) {
      e.preventDefault(); // 폼이 제출되지 않게 막고 선택으로 처리
      pickSug(sug[activeSug]);
    }
  };

  // 자동완성 선택 시: 그 가맹점의 최근 거래 기준으로 메모·구분·귀속자·카테고리·결제수단 채움
  const pickSug = (s: store.MerchantSuggestion) => {
    // 지난 거래의 카드가 이제 해지됐으면 채우지 않는다(선택지에 없어 빈칸으로 보이는데 그 카드로 저장되던 문제)
    const pm = refs.paymentMethods.find((p) => p.id === s.paymentMethodId);
    setF((prev) => ({
      ...prev,
      merchant: s.merchant,
      memo: s.memo,
      direction: s.direction || prev.direction,
      memberId: s.memberId ? String(s.memberId) : prev.memberId,
      categoryId: s.categoryId ? String(s.categoryId) : "",
      paymentMethodId: pm && !isClosed(pm) ? String(pm.id) : "",
    }));
    closeSug();
  };

  // 자동완성 항목의 부가 설명(카테고리 · 귀속자 · 결제수단)
  const sugMeta = (s: store.MerchantSuggestion) =>
    [
      refs.categories.find((c) => c.id === s.categoryId)?.name,
      refs.members.find((m) => m.id === s.memberId)?.name,
      refs.paymentMethods.find((p) => p.id === s.paymentMethodId)?.name,
    ]
      .filter(Boolean)
      .join(" · ");

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setErr("");
    const amount = parseAmount(f.amount);
    if (!f.date || !amount || amount <= 0) {
      setErr("날짜와 금액(양수)을 입력하세요.");
      return;
    }
    try {
      await AddTransaction(
        new store.Transaction({
          id: 0,
          date: f.date,
          amount,
          direction: f.direction,
          merchant: f.merchant,
          memo: f.memo,
          memberId: f.memberId ? Number(f.memberId) : undefined,
          categoryId: f.categoryId ? Number(f.categoryId) : undefined,
          paymentMethodId: f.paymentMethodId ? Number(f.paymentMethodId) : undefined,
          source: "manual",
          excludePerf: f.excludePerf,
          ...installmentValues(inst, instOn),
        })
      );
      const months = installmentValues(inst, instOn).installmentMonths;
      // 금액만 바꿔 연속 입력하는 경우가 많아 금액만 비우고 나머지는 유지한다.
      // 할부는 한 건짜리라 다음 입력에 따라가지 않게 일시불로 되돌린다.
      setF({ ...f, amount: "" });
      setInst(EMPTY_INSTALLMENT);
      setShowSug(false);
      setDone(`${f.date.slice(5)} ${f.merchant || "(내용 없음)"} ${won(amount)}${months > 0 ? ` (${months}개월 할부)` : ""}`);
      amountRef.current?.focus();
      onAdded();
    } catch (e: any) {
      setErr(String(e));
    }
  };

  const cats = categoryOptions(refs.categories, f.direction);

  return (
    <Portal>
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-3 backdrop-blur-sm sm:p-6"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
    <form
      role="dialog"
      aria-modal="true"
      aria-label="거래 등록"
      className="surface max-h-[92vh] w-full max-w-3xl overflow-y-auto p-5 sm:p-6"
      onSubmit={submit}
    >
      <div className="mb-4 flex items-center justify-between gap-3">
        <div className="flex items-center gap-3">
          <IconTile icon={PlusCircle} tone="mint" size="sm" />
          <h3 className="section-title">거래 등록</h3>
        </div>
        <button type="button" onClick={onClose} className="btn-icon shrink-0" aria-label="닫기" title="닫기 (Esc)">
          <X className="h-4 w-4" />
        </button>
      </div>
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 mb-3">
        <DateInput aria-label="날짜" value={f.date} onChange={(v) => setF({ ...f, date: v })} />
        <select
          className="input-field"
          value={f.direction}
          onChange={(e) => setF({ ...f, direction: e.target.value, categoryId: "" })}
        >
          <option value="expense">지출</option>
          <option value="income">수입</option>
          <option value="transfer">이체</option>
        </select>
        <input
          ref={amountRef}
          type="text"
          inputMode="numeric"
          className="input-field num"
          placeholder="금액 (원)"
          value={f.amount}
          onChange={(e) => setF({ ...f, amount: formatAmount(e.target.value) })}
        />
        <div className="relative">
          <input
            type="text"
            className="input-field"
            placeholder="내용 / 가맹점 (예: 동창회 회비)"
            value={f.merchant}
            onChange={(e) => onMerchant(e.target.value)}
            onFocus={() => sug.length > 0 && setShowSug(true)}
            onBlur={() => setTimeout(closeSug, 150)}
            onKeyDown={onMerchantKey}
            autoComplete="off"
            role="combobox"
            aria-expanded={showSug}
            aria-controls="ac-merchant-list"
            aria-activedescendant={activeSug >= 0 ? `ac-merchant-${activeSug}` : undefined}
          />
          {showSug && (
            <ul
              className="absolute left-0 right-0 top-full z-30 mt-1 max-h-60 overflow-auto rounded-xl border border-white/10 bg-ink-800 p-1 shadow-2xl"
              id="ac-merchant-list"
              role="listbox"
              ref={sugListRef}
            >
              {sug.map((s, i) => (
                <li
                  key={i}
                  id={`ac-merchant-${i}`}
                  role="option"
                  aria-selected={i === activeSug}
                  className={`flex cursor-pointer items-baseline justify-between gap-3 rounded-lg px-3 py-2 text-sm ${
                    i === activeSug ? "bg-mint-500/10 text-mint-300" : "text-zinc-200"
                  }`}
                  onMouseDown={() => pickSug(s)}
                  onMouseEnter={() => setActiveSug(i)}
                >
                  <span className="truncate">{s.merchant}</span>
                  {sugMeta(s) && <span className="label-mono shrink-0">{sugMeta(s)}</span>}
                </li>
              ))}
            </ul>
          )}
        </div>
      </div>
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 mb-3">
        <select
          className="input-field"
          value={f.memberId}
          onChange={(e) => setF({ ...f, memberId: e.target.value })}
        >
          <option value="">귀속자 선택</option>
          {refs.members.map((m) => (
            <option key={m.id} value={m.id}>{m.name}</option>
          ))}
        </select>
        <select
          className="input-field"
          value={f.categoryId}
          onChange={(e) =>
            setF({
              ...f,
              categoryId: e.target.value,
              // 카테고리 기본 귀속자 (직접 고른 귀속자는 그대로)
              memberId: memberForCategory(refs.categories, f.categoryId, e.target.value, f.memberId, dadId ? String(dadId) : ""),
            })
          }
        >
          <option value="">카테고리 선택</option>
          {cats.map((c) => (
            <option key={c.id} value={c.id}>{c.label}</option>
          ))}
        </select>
        <select
          className="input-field"
          value={f.paymentMethodId}
          onChange={(e) => setF({ ...f, paymentMethodId: e.target.value })}
        >
          <option value="">결제수단 선택</option>
          {openMethods(refs.paymentMethods).map((p) => (
            <option key={p.id} value={p.id}>{p.name}</option>
          ))}
        </select>
        <input
          type="text"
          className="input-field"
          placeholder="메모"
          value={f.memo}
          onChange={(e) => setF({ ...f, memo: e.target.value })}
        />
      </div>
      {instOn && (
        <InstallmentFields
          className="mb-3"
          value={inst}
          onChange={setInst}
          amount={parseAmount(f.amount) || 0}
        />
      )}
      <div className="flex flex-wrap items-center gap-4">
        <label
          className="flex items-center gap-2 text-sm text-zinc-300"
          title="세금·공과금처럼 카드사가 실적에 넣어주지 않는 결제"
        >
          <input
            type="checkbox"
            className="accent-mint-500"
            checked={f.excludePerf}
            onChange={(e) => setF({ ...f, excludePerf: e.target.checked })}
          />
          실적 제외
        </label>
        <div className="ml-auto flex items-center gap-2">
          <button type="button" className="btn-ghost" onClick={onClose}>
            닫기
          </button>
          <button type="submit" className="btn-primary">
            <Plus className="h-4 w-4" />
            등록
          </button>
        </div>
      </div>
      {err && <p className="mt-3 text-sm text-rose-300">{err}</p>}
      {done && !err && (
        <p className="mt-3 flex items-center gap-1.5 text-sm text-emerald-300">
          <CheckCircle2 className="h-4 w-4" />
          등록됨: <span className="num">{done}</span>
          <span className="text-zinc-500">· 금액만 바꿔 이어서 등록할 수 있습니다</span>
        </p>
      )}
      <p className="mt-3 text-xs leading-relaxed text-zinc-500">
        이미 학습된 가맹점·금액이면 규칙대로 자동 분류됩니다(기본 귀속자보다 규칙이 우선).
        새 거래는 카테고리까지 골라 등록하면 다음부터 자동 분류되도록 규칙으로 학습됩니다.
        규칙과 다르게 처리하려면 등록 후 해당 행을 수정하세요.
        <br />
        <strong className="text-zinc-300">실적 제외</strong>를 켜면 이 결제는 카드 실적 계산에서만 빠지고, 지출 통계에는 그대로 포함됩니다.
      </p>
    </form>
    </div>
    </Portal>
  );
}

// 클릭 정렬 헤더. 현재 정렬 컬럼이면 방향 화살표(▲/▼)를 표시한다.
function SortTh({
  col,
  sort,
  onSort,
  num,
  children,
}: {
  col: string;
  sort: string;
  onSort: (col: string) => void;
  num?: boolean;
  children: React.ReactNode;
}) {
  const active = sort === `${col}_asc` || sort === `${col}_desc`;
  const arrow = !active ? "" : sort.endsWith("_asc") ? " ▲" : " ▼";
  return (
    <th
      className={`cursor-pointer select-none px-3 py-3 font-normal ${num ? "text-right" : "text-left"} ${
        active ? "text-mint-300" : ""
      }`}
      onClick={() => onSort(col)}
      title="클릭하여 정렬"
    >
      {children}
      <span>{arrow}</span>
    </th>
  );
}

export default function Transactions({
  refs,
  month,
  setMonth,
  unclassifiedOnly,
  setUnclassifiedOnly,
}: {
  refs: Refs;
  month: string;
  setMonth: (m: string) => void;
  unclassifiedOnly: boolean;
  setUnclassifiedOnly: (v: boolean) => void;
}) {
  const [txs, setTxs] = useState<store.Transaction[]>([]);
  // 삭제 등 되돌리기 어려운 동작 앞의 확인 모달
  const [confirm, confirmUI] = useConfirm();
  const [loading, setLoading] = useState(true);
  // 수동 등록 팝업 (addDate: 달력에서 날짜를 골라 열었으면 그 날)
  const [adding, setAdding] = useState(false);
  const [addDate, setAddDate] = useState<string | undefined>(undefined);
  const closeAdding = useCallback(() => setAdding(false), []);
  const openAdding = (date?: string) => {
    setAddDate(date);
    setAdding(true);
  };

  // 보기: 목록 | 달력 (마지막으로 고른 것을 기억한다)
  const [view, setViewState] = useState<"list" | "calendar">(() => {
    try {
      return localStorage.getItem(VIEW_KEY) === "calendar" ? "calendar" : "list";
    } catch {
      return "list";
    }
  });
  const setView = (v: "list" | "calendar") => {
    setViewState(v);
    try {
      localStorage.setItem(VIEW_KEY, v);
    } catch {
      // 기억하지 못해도 이번에는 바뀐 보기로 쓴다
    }
  };
  // 달력에서 고른 날. 달을 바꾸면 그 달이 이번 달이면 오늘, 아니면 비워 둔다.
  const todayStr = today();
  const [selDay, setSelDay] = useState<string | null>(null);
  useEffect(() => {
    setSelDay(todayStr.startsWith(month) ? todayStr : null);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [month]);
  // 달력의 출퇴근 표시(출퇴근 일정을 넣은 교통카드가 있을 때). 못 읽으면 표시만 빠진다.
  const [commute, setCommute] = useState<store.CommuteCal[]>([]);
  const beginCommute = useLatest();
  const loadCommute = useCallback(async () => {
    const latest = beginCommute();
    try {
      const c = (await GetCommuteCalendar(month)) ?? [];
      if (latest()) setCommute(c);
    } catch {
      if (latest()) setCommute([]);
    }
  }, [month, beginCommute]);
  useEffect(() => {
    if (view === "calendar") loadCommute();
  }, [view, loadCommute]);
  const setCommuteDay = async (subId: number, date: string, state: string) => {
    try {
      await SetCommuteDay(subId, date, state);
    } catch (e: any) {
      setMsg(String(e));
    }
    loadCommute();
    load(); // 추정 교통비 거래 금액이 바뀌었을 수 있다
  };
  const [editTx, setEditTx] = useState<store.Transaction | null>(null);
  // 정기결제로 등록할 거래 id (모달이 열려 있을 때만 값이 있다)
  const [subTxId, setSubTxId] = useState<number | null>(null);
  // 바구니에서 낸 것으로 연결할 거래 (모달이 열려 있을 때만 값이 있다)
  const [basketTx, setBasketTx] = useState<store.Transaction | null>(null);
  const [selected, setSelected] = useState<Set<number>>(new Set());
  const [canUndo, setCanUndo] = useState(false);
  const [msg, setMsg] = useState("");

  // 필터 상태
  const [q, setQ] = useState("");
  const [direction, setDirection] = useState("");
  const [categoryId, setCategoryId] = useState("");
  const [memberId, setMemberId] = useState("");
  const [pmId, setPmId] = useState("");
  const [amountMin, setAmountMin] = useState("");
  const [amountMax, setAmountMax] = useState("");
  const [sort, setSort] = useState("date_desc");

  // 일괄 분류 선택값
  const [bulkMember, setBulkMember] = useState("");
  const [bulkCategory, setBulkCategory] = useState("");
  const [bulkLearn, setBulkLearn] = useState(false);

  const buildFilter = useCallback(
    () =>
      new store.TxFilter({
        month,
        unclassifiedOnly,
        query: q.trim(),
        direction,
        categoryId: categoryId ? Number(categoryId) : 0,
        memberId: memberId ? Number(memberId) : 0,
        paymentMethodId: pmId ? Number(pmId) : 0,
        amountMin: amountMin ? parseAmount(amountMin) : 0,
        amountMax: amountMax ? parseAmount(amountMax) : 0,
        sort,
      }),
    [month, unclassifiedOnly, q, direction, categoryId, memberId, pmId, amountMin, amountMax, sort]
  );

  const begin = useLatest();
  const load = useCallback(async () => {
    const latest = begin();
    setLoading(true);
    try {
      const [list, undo] = await Promise.all([ListTransactions(buildFilter()), CanUndo()]);
      if (!latest()) return;
      setTxs(list);
      setSelected(new Set());
      setCanUndo(undo);
    } finally {
      if (latest()) setLoading(false);
    }
  }, [buildFilter, begin]);

  // 필터 변경 시 250ms 디바운스로 재조회(타이핑마다 쿼리하지 않도록)
  useEffect(() => {
    const id = setTimeout(load, 250);
    return () => clearTimeout(id);
  }, [load]);

  const resetFilters = () => {
    setQ("");
    setDirection("");
    setCategoryId("");
    setMemberId("");
    setPmId("");
    setAmountMin("");
    setAmountMax("");
    setSort("date_desc");
    setUnclassifiedOnly(false);
  };

  // 헤더 클릭: 같은 컬럼이면 방향 토글, 다른 컬럼이면 그 컬럼 내림차순부터.
  const toggleSort = (col: string) => {
    setSort((cur) => (cur === `${col}_desc` ? `${col}_asc` : `${col}_desc`));
  };

  // 단건 삭제: 무엇을 지우는지 보여 주고 확인을 받는다(되돌리기로 복원 가능)
  const remove = async (t: store.Transaction) => {
    const ok = await confirm({
      title: "이 거래를 삭제할까요?",
      danger: true,
      confirmLabel: "삭제",
      detail: (
        <>
          <span className="cf-d-main">{t.merchant || "(내용 없음)"}</span>
          <span className={`cf-d-amt ${t.direction}`}>{won(t.amount)}</span>
          <span className="cf-d-sub">
            {t.date} · {DIRECTION_LABEL[t.direction] ?? t.direction}
            {t.categoryName && ` · ${t.categoryName}`}
            {t.memberName && ` · ${t.memberName}`}
          </span>
        </>
      ),
      message: t.subscriptionName ? (
        <>
          정기결제 <strong>{t.subscriptionName}</strong>의 이 달 결제입니다. 지우면 이 달은 다시 자동 등록되지
          않습니다. 삭제 후 <strong>↩ 삭제 취소</strong>로 복원할 수 있습니다.
        </>
      ) : (
        <>삭제 후 <strong>↩ 삭제 취소</strong>로 복원할 수 있습니다.</>
      ),
    });
    if (!ok) return;
    await DeleteTransaction(t.id);
    setMsg(`"${t.merchant || "거래"}" ${won(t.amount)}을(를) 삭제했습니다.`);
    load();
  };

  const applyRules = async () => {
    const n = await ApplyRulesToUnclassified(month);
    setMsg(n > 0 ? `규칙으로 ${n}건을 자동 분류했습니다.` : "규칙에 맞는 미분류 거래가 없습니다.");
    load();
  };

  const exportCsv = async () => {
    const r = await ExportCSV(buildFilter());
    if (r.path) setMsg(`${r.count}건을 내보냈습니다: ${r.path}`);
  };

  const undo = async () => {
    const n = await UndoDelete();
    setMsg(n > 0 ? `${n}건을 복원했습니다.` : "복원할 항목이 없습니다.");
    load();
  };

  const toggle = (id: number) =>
    setSelected((prev) => {
      const next = new Set(prev);
      next.has(id) ? next.delete(id) : next.add(id);
      return next;
    });
  const allChecked = txs.length > 0 && selected.size === txs.length;
  const toggleAll = () =>
    setSelected(allChecked ? new Set() : new Set(txs.map((t) => t.id)));

  const bulkClassify = async () => {
    if (selected.size === 0) return;
    await BatchClassify(
      [...selected],
      bulkMember ? Number(bulkMember) : 0,
      bulkCategory ? Number(bulkCategory) : 0,
      bulkLearn
    );
    setBulkMember("");
    setBulkCategory("");
    load();
  };

  // 세금·공과금처럼 카드사가 실적에 안 넣어주는 결제를 일괄로 표시/해제한다.
  // (여러 달치를 몰아서 정리할 때 한 건씩 모달을 여는 것보다 빠르다)
  const bulkExclude = async (exclude: boolean) => {
    if (selected.size === 0) return;
    const n = selected.size;
    await BatchSetExcludePerf([...selected], exclude);
    setMsg(`${n}건을 카드 실적에서 ${exclude ? "제외" : "포함"}했습니다.`);
    load();
  };

  const bulkDelete = async () => {
    if (selected.size === 0) return;
    const picked = txs.filter((r) => selected.has(r.id));
    const sum = picked.reduce((a, r) => a + r.amount, 0);
    const ok = await confirm({
      title: `${selected.size}건을 삭제할까요?`,
      danger: true,
      confirmLabel: `${selected.size}건 삭제`,
      detail: (
        <>
          <span className="cf-d-main">선택한 거래 {selected.size}건</span>
          <span className="cf-d-amt">{won(sum)}</span>
          <span className="cf-d-sub">
            {picked.slice(0, 3).map((r) => r.merchant || "(내용 없음)").join(", ")}
            {picked.length > 3 && ` 외 ${picked.length - 3}건`}
          </span>
        </>
      ),
      message: <>삭제 후 <strong>↩ 삭제 취소</strong>로 복원할 수 있습니다.</>,
    });
    if (!ok) return;
    await BatchDelete([...selected]);
    setMsg(`${selected.size}건을 삭제했습니다.`);
    load();
  };

  const amtColor: Record<string, string> = {
    income: "text-emerald-300",
    expense: "text-rose-300",
    transfer: "text-sky-300",
  };
  const selCls = "input-field !w-auto min-w-[8rem]";

  return (
    <div>
      <div className="mb-6 flex items-center justify-between gap-3">
        <div className="flex min-w-0 items-center gap-3">
          <IconTile icon={Receipt} tone="mint" />
          <div className="min-w-0">
            <h2 className="text-2xl font-light tracking-tight text-white">거래 내역</h2>
            <p className="label-mono num">{loading && txs.length === 0 ? "불러오는 중…" : `${txs.length} items`}</p>
          </div>
        </div>
        <button type="button" className="btn-primary shrink-0" onClick={() => openAdding()}>
          <Plus className="h-4 w-4" />
          거래 등록
        </button>
      </div>

      {adding && <ManualForm refs={refs} initialDate={addDate} onAdded={load} onClose={closeAdding} />}
      {confirmUI}

      {/* 날짜 한 줄, 나머지 조건 한 줄로 나눠 어중간한 줄바꿈을 없앤다 */}
      <div className="surface mb-4 space-y-3 p-4">
        <div className="flex flex-wrap items-center gap-3">
          <MonthPicker value={month} onChange={setMonth} />
          <div className="glass-pill inline-flex p-1" role="group" aria-label="보기">
            <button
              type="button"
              aria-pressed={view === "list"}
              className={`pill-item inline-flex items-center gap-1.5 ${view === "list" ? "pill-item-active" : ""}`}
              onClick={() => setView("list")}
            >
              <List className="h-3.5 w-3.5" />
              목록
            </button>
            <button
              type="button"
              aria-pressed={view === "calendar"}
              className={`pill-item inline-flex items-center gap-1.5 ${view === "calendar" ? "pill-item-active" : ""}`}
              onClick={() => setView("calendar")}
            >
              <CalendarDays className="h-3.5 w-3.5" />
              달력
            </button>
          </div>
          <div className="glass-pill inline-flex p-1">
            <button
              type="button"
              aria-pressed={unclassifiedOnly}
              className={`pill-item ${unclassifiedOnly ? "pill-item-active" : ""}`}
              onClick={() => setUnclassifiedOnly(!unclassifiedOnly)}
            >
              미분류만
            </button>
          </div>
          <button className="btn-ghost ml-auto" onClick={resetFilters}>
            <RotateCcw className="h-4 w-4" />
            필터 초기화
          </button>
        </div>
        <div className="flex flex-wrap items-center gap-3">
          <div className="relative min-w-[12rem] flex-1">
            <Search className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-zinc-500" />
            <input
              type="text"
              className="input-field !pl-9"
              placeholder="가맹점·메모 검색"
              value={q}
              onChange={(e) => setQ(e.target.value)}
            />
          </div>
          <select className={selCls} value={direction} onChange={(e) => setDirection(e.target.value)}>
            <option value="">구분 전체</option>
            <option value="expense">지출</option>
            <option value="income">수입</option>
            <option value="transfer">이체</option>
          </select>
          <select className={selCls} value={categoryId} onChange={(e) => setCategoryId(e.target.value)}>
            {/* 주를 고르면 하위 부 거래까지 함께 조회된다 */}
            <option value="">카테고리 전체</option>
            {categoryOptions(refs.categories).map((c) => (
              <option key={c.id} value={c.id}>{c.label}</option>
            ))}
          </select>
          <select className={selCls} value={memberId} onChange={(e) => setMemberId(e.target.value)}>
            <option value="">귀속자 전체</option>
            {refs.members.map((m) => (
              <option key={m.id} value={m.id}>{m.name}</option>
            ))}
          </select>
          <select className={selCls} value={pmId} onChange={(e) => setPmId(e.target.value)}>
            <option value="">결제수단 전체</option>
            {[...refs.paymentMethods]
              .sort((a, b) => Number(isClosed(a)) - Number(isClosed(b)))
              .map((p) => (
                <option key={p.id} value={p.id}>{methodLabel(p)}</option>
              ))}
          </select>
          <input
            type="text"
            inputMode="numeric"
            className="input-field num !w-28"
            placeholder="최소액"
            value={amountMin}
            onChange={(e) => setAmountMin(formatAmount(e.target.value))}
          />
          <input
            type="text"
            inputMode="numeric"
            className="input-field num !w-28"
            placeholder="최대액"
            value={amountMax}
            onChange={(e) => setAmountMax(formatAmount(e.target.value))}
          />
        </div>
      </div>

      <div className="mb-3 flex flex-wrap items-center gap-3">
        <span className="chip num">{txs.length}건</span>
        <button
          className="btn-ghost !border-amber-400/25 !bg-amber-500/10 !text-amber-200 hover:!bg-amber-500/20"
          onClick={applyRules}
        >
          <Wand2 className="h-4 w-4" />
          규칙으로 미분류 분류
        </button>
        <button className="btn-ghost" onClick={exportCsv}>
          <Download className="h-4 w-4" />
          CSV 내보내기
        </button>
        {canUndo && (
          <button className="btn-ghost" onClick={undo}>
            <Undo2 className="h-4 w-4" />
            ↩ 삭제 취소
          </button>
        )}
      </div>

      {msg && (
        <div role="status" className="surface mb-3 flex items-start gap-3 p-3.5">
          <span className="mt-1.5 h-2 w-2 shrink-0 rounded-full bg-mint-400" />
          <p className="min-w-0 flex-1 text-sm leading-relaxed text-zinc-300">{msg}</p>
        </div>
      )}

      {view === "calendar" && (
        <div className="grid items-start gap-4 lg:grid-cols-[minmax(0,1fr)_360px]">
          <div className="surface p-4">
            <TxCalendar month={month} txs={txs} selected={selDay} today={todayStr} onSelect={setSelDay} commute={commute} />
          </div>
          <div className="surface p-4 lg:sticky lg:top-4">
            <DayPanel
              date={selDay}
              txs={txs}
              onAdd={openAdding}
              onEdit={setEditTx}
              onDelete={remove}
              commute={commute}
              onCommute={setCommuteDay}
            />
          </div>
        </div>
      )}

      {view === "list" && selected.size > 0 && (
        <div className="surface mb-3 flex flex-wrap items-center gap-3 p-3.5">
          <span className="text-sm text-zinc-300">
            <strong className="num text-mint-300">{selected.size}건</strong> 선택됨
          </span>
          <select className={selCls} value={bulkMember} onChange={(e) => setBulkMember(e.target.value)}>
            <option value="">귀속자 변경</option>
            {refs.members.map((m) => (
              <option key={m.id} value={m.id}>{m.name}</option>
            ))}
          </select>
          <select
            className={selCls}
            value={bulkCategory}
            onChange={(e) => {
              setBulkCategory(e.target.value);
              setBulkMember(memberForCategory(refs.categories, bulkCategory, e.target.value, bulkMember));
            }}
          >
            <option value="">카테고리 변경</option>
            {categoryOptions(refs.categories).map((c) => (
              <option key={c.id} value={c.id}>{c.label}</option>
            ))}
          </select>
          <label className="flex items-center gap-2 text-xs text-zinc-300">
            <input
              type="checkbox"
              className="accent-mint-500"
              checked={bulkLearn}
              onChange={(e) => setBulkLearn(e.target.checked)}
            />
            규칙 학습
          </label>
          <button className="btn-primary" onClick={bulkClassify} disabled={!bulkMember && !bulkCategory}>
            일괄 적용
          </button>
          <button className="btn-ghost" onClick={() => bulkExclude(true)} title="세금·공과금 등을 카드 실적에서 빼기">
            실적 제외
          </button>
          <button className="btn-ghost" onClick={() => bulkExclude(false)}>실적 포함</button>
          <button className="btn-danger" onClick={bulkDelete}>
            <Trash2 className="h-4 w-4" />
            일괄 삭제
          </button>
          <button className="btn-ghost ml-auto" onClick={() => setSelected(new Set())}>선택 해제</button>
        </div>
      )}

      {view === "list" && (
      <div className="surface overflow-x-auto">
        <table className="w-full text-sm text-zinc-200">
          <thead>
            <tr className="table-head border-b border-white/[0.07]">
              <th className="w-10 px-3 py-3">
                <input
                  type="checkbox"
                  className="accent-mint-500"
                  checked={allChecked}
                  onChange={toggleAll}
                />
              </th>
              <SortTh col="date" sort={sort} onSort={toggleSort}>날짜</SortTh>
              <SortTh col="merchant" sort={sort} onSort={toggleSort}>내용</SortTh>
              <SortTh col="amount" sort={sort} onSort={toggleSort} num>금액</SortTh>
              <SortTh col="direction" sort={sort} onSort={toggleSort}>구분</SortTh>
              <SortTh col="member" sort={sort} onSort={toggleSort}>귀속자</SortTh>
              <SortTh col="category" sort={sort} onSort={toggleSort}>카테고리</SortTh>
              <SortTh col="payment" sort={sort} onSort={toggleSort}>결제수단</SortTh>
              <th className="px-3 py-3"></th>
            </tr>
          </thead>
          <tbody>
            {loading && txs.length === 0 && <TableSkeleton cols={9} />}
            {txs.map((t) => {
              const unclassified = !t.memberId || !t.categoryId;
              const isSel = selected.has(t.id);
              return (
                <tr
                  key={t.id}
                  className={`table-row ${
                    isSel
                      ? "bg-mint-500/[0.08]"
                      : unclassified
                      ? "bg-amber-400/[0.06] shadow-[inset_2px_0_0_0] shadow-amber-400/60"
                      : ""
                  }`}
                >
                  <td className="px-3 py-2.5">
                    <input
                      type="checkbox"
                      className="accent-mint-500"
                      checked={isSel}
                      onChange={() => toggle(t.id)}
                    />
                  </td>
                  <td className="num whitespace-nowrap px-3 py-2.5 text-zinc-400">{t.date}</td>
                  <td className="px-3 py-2.5">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span>{t.merchant || "-"}</span>
                      {t.autoClassified && <span className="badge bg-sky-500/10 text-sky-300">자동</span>}
                      {t.source === "manual" && <span className="badge bg-white/[0.06] text-zinc-300">수동</span>}
                      {t.source === "card_alert" && <span className="badge bg-white/[0.06] text-zinc-300" title="휴대폰 카드 알림으로 등록된 거래">알림</span>}
                      {/* 정기결제의 한 달치로 연결된 거래(원본·직접 입력·자동 등록 모두) */}
                      {(t.subscriptionName || t.source === "subscription") && (
                        <span
                          className="badge bg-mint-500/10 text-mint-300"
                          title={
                            (t.subscriptionName ? `정기결제 "${t.subscriptionName}"` : "정기결제") +
                            (t.source === "subscription" ? " · 자동 등록된 거래" : " · 이 달 결제로 연결됨")
                          }
                        >
                          <Repeat className="h-3 w-3" />
                          정기{t.source === "subscription" ? " · 자동" : ""}
                        </span>
                      )}
                      {t.prepaidName && (
                        <span
                          className="badge bg-sky-500/10 text-sky-300"
                          title={`선불권 "${t.prepaidName}"의 충전 거래 (사용·차감은 지출로 잡히지 않음)`}
                        >
                          <Ticket className="h-3 w-3" />
                          선불 충전 · {t.prepaidName}
                        </span>
                      )}
                      {t.duesName && (
                        <span
                          className="badge bg-amber-500/10 text-amber-300"
                          title={`회비 "${t.duesName}"의 납부로 장부에 들어간 거래 (정기결제 > 회비 > 내역에서 뺄 수 있음)`}
                        >
                          <Users className="h-3 w-3" />
                          회비 · {t.duesName}
                        </span>
                      )}
                      {t.transitName && (
                        <span
                          className="badge bg-sky-500/10 text-sky-300"
                          title={`교통카드 "${t.transitName}"의 한 달 실부담(요금 − 환급). 금액은 정기결제 > 교통카드에서 고치세요`}
                        >
                          <TrainFront className="h-3 w-3" />
                          교통카드 · {t.transitName}
                        </span>
                      )}
                      {t.basketName && (
                        <span className="badge bg-mint-500/10 text-mint-300" title={`바구니 "${t.basketName}"에서 낸 지출 (바구니 탭 > 기록에서 뺄 수 있음)`}>
                          <PiggyBank className="h-3 w-3" />
                          바구니 · {t.basketName}
                        </span>
                      )}
                      {t.installmentMonths > 0 && (
                        <span
                          className="badge bg-orange-500/10 text-orange-300"
                          title={`${t.installmentMonths}개월 할부${t.installmentRateBp ? ` · 연 수수료율 ${t.installmentRateBp / 100}%` : " · 무이자"} — 지출 통계에는 전액, 카드값은 회차별로 청구`}
                        >
                          할부 {t.installmentMonths}개월
                        </span>
                      )}
                      {t.excludePerf && (
                        <span className="badge bg-amber-500/10 text-amber-300" title="카드 실적 계산에서 제외됨">
                          실적제외
                        </span>
                      )}
                    </div>
                    {t.memo && <div className="mt-0.5 text-xs text-zinc-500">{t.memo}</div>}
                  </td>
                  <td className={`num whitespace-nowrap px-3 py-2.5 text-right font-medium ${amtColor[t.direction] ?? ""}`}>
                    {won(t.amount)}
                  </td>
                  <td className="px-3 py-2.5 text-zinc-300">{DIRECTION_LABEL[t.direction]}</td>
                  <td className="px-3 py-2.5">
                    {t.memberName || <span className="text-zinc-500">미지정</span>}
                  </td>
                  <td className="px-3 py-2.5">
                    {t.categoryName || <span className="text-amber-300">미분류</span>}
                  </td>
                  <td className="px-3 py-2.5">
                    <PmChip
                      name={t.paymentMethodName}
                      type={refs.paymentMethods.find((p) => p.id === t.paymentMethodId)?.type}
                      color={refs.paymentMethods.find((p) => p.id === t.paymentMethodId)?.color}
                      closedAt={refs.paymentMethods.find((p) => p.id === t.paymentMethodId)?.closedAt}
                    />
                  </td>
                  <td className="px-3 py-2.5">
                    <div className="flex items-center justify-end gap-1">
                      {/* 지출만 정기결제가 될 수 있다 */}
                      {/* 이미 정기결제에 연결된 거래는 다시 등록할 필요가 없어 버튼을 숨긴다 */}
                      {t.direction === "expense" && !t.subscriptionName && !t.duesName && !t.transitName && t.source !== "subscription" && (
                        <button
                          className="btn-icon"
                          onClick={() => setSubTxId(t.id)}
                          title="다음 달부터 매달 자동 등록되는 정기결제로 만들기"
                          aria-label="정기결제로 등록"
                        >
                          <Repeat className="h-4 w-4" />
                        </button>
                      )}
                      {/* 축의금 · 재산세처럼 목돈 바구니에서 낸 지출 */}
                      {t.direction === "expense" && !t.basketName && !t.transitName && (
                        <button
                          className="btn-icon"
                          onClick={() => setBasketTx(t)}
                          title="바구니에서 냄 — 목돈 바구니 잔액에서 꺼낸 지출로 연결"
                          aria-label="바구니에서 냄"
                        >
                          <PiggyBank className="h-4 w-4" />
                        </button>
                      )}
                      <button className="btn-icon" onClick={() => setEditTx(t)} title="수정" aria-label="수정">
                        <Pencil className="h-4 w-4" />
                      </button>
                      <button
                        className="btn-icon hover:!border-rose-400/30 hover:!text-rose-300"
                        onClick={() => remove(t)}
                        title="삭제"
                        aria-label="삭제"
                      >
                        <Trash2 className="h-4 w-4" />
                      </button>
                    </div>
                  </td>
                </tr>
              );
            })}
            {!loading && txs.length === 0 && (
              <tr>
                <td colSpan={9} className="px-3 py-10 text-center text-zinc-500">거래가 없습니다</td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
      )}

      {editTx && (
        <EditModal
          tx={editTx}
          refs={refs}
          onClose={() => setEditTx(null)}
          onSaved={() => {
            setEditTx(null);
            load();
          }}
        />
      )}

      {basketTx && (
        <BasketSpendModal
          tx={basketTx}
          onClose={() => setBasketTx(null)}
          onSaved={() => {
            setBasketTx(null);
            load(); // 행에 바구니 배지가 바로 붙게
          }}
        />
      )}

      {subTxId !== null && (
        <SubscribeModal
          txId={subTxId}
          onClose={() => setSubTxId(null)}
          onSaved={(s) => {
            setSubTxId(null);
            load(); // 원본 행에 정기 배지가 바로 붙게
            setMsg(`"${s.name}"을(를) ${s.startYm}부터 정기결제로 추적합니다. 정기결제 탭에서 확인하세요.`);
          }}
        />
      )}
    </div>
  );
}
