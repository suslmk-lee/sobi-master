import { store } from "../wailsjs/go/models";

export interface Refs {
  members: store.Member[];
  categories: store.Category[];
  paymentMethods: store.PaymentMethod[];
}

// 정수로 반올림해 찍는다 — CountUp 애니메이션 중간값(4,063,679.873)이 소수 자리까지 나오지 않게
export const won = (n: number) => Math.round(n).toLocaleString("ko-KR") + "원";

// "1234567" → "1,234,567" : 숫자만 남기고 천 단위 쉼표를 붙인다.
export const formatAmount = (s: string) => {
  const digits = s.replace(/[^\d]/g, "");
  return digits ? Number(digits).toLocaleString("ko-KR") : "";
};
export const parseAmount = (s: string) => Number(s.replace(/[^\d]/g, ""));

export const thisMonth = () => {
  const d = new Date();
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}`;
};

export const today = () => {
  const d = new Date();
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(
    d.getDate()
  ).padStart(2, "0")}`;
};

// 카테고리 계층(주/부) 옵션 목록. 백엔드가 주 그룹 → 그 안의 부 순서로 정렬해 주므로
// 순서대로 뿌리면서 부만 들여쓰기하면 계층이 그대로 보인다.
// kind 를 주면 그 종류(income/expense/transfer)만 남긴다.
export function categoryOptions(
  categories: store.Category[],
  kind?: string
): { id: number; label: string; isSub: boolean }[] {
  return categories
    .filter((c) => !kind || c.kind === kind)
    .map((c) => ({
      id: c.id,
      label: c.parentId ? `　└ ${c.name}` : c.name,
      isSub: !!c.parentId,
    }));
}

// 주(대분류) 카테고리만. 상위 선택 드롭다운에 쓴다.
export const mainCategories = (categories: store.Category[], kind?: string) =>
  categories.filter((c) => !c.parentId && (!kind || c.kind === kind));

export const DIRECTION_LABEL: Record<string, string> = {
  income: "수입",
  expense: "지출",
  transfer: "이체",
};

// ── 결제수단 해지(보관) ──
// closedAt 이 오늘 이전(또는 오늘)이면 해지된 결제수단이다. 빈 문자열은 사용 중.
export const isClosed = (
  pm: { closedAt?: string } | undefined | null,
  now: string = today()
) => !!pm && !!pm.closedAt && pm.closedAt <= now;

export const openMethods = (list: store.PaymentMethod[]) =>
  list.filter((p) => !isClosed(p));

// 새 항목용 선택지: 사용 중인 것만. currentId 가 해지된 수단이면 그것만 예외로 남긴다.
export const selectableMethods = (
  list: store.PaymentMethod[],
  currentId?: number | string | null
) =>
  list.filter(
    (p) => !isClosed(p) || (currentId != null && String(p.id) === String(currentId))
  );

export const methodLabel = (pm: { name: string; closedAt?: string }) =>
  isClosed(pm) ? `${pm.name} (해지)` : pm.name;

export const CLOSED_HINT = "해지된 카드입니다 — 다른 결제수단으로 바꾸세요";

// 카테고리 기본 귀속자(설정 > 카테고리 수정). 부는 자기 값이 없으면 상위 주의 값을 쓴다.
export function defaultMemberOf(categories: store.Category[], categoryId: string | number): number | undefined {
  const c = categories.find((x) => x.id === Number(categoryId));
  if (!c) return undefined;
  return c.defaultMemberId ?? c.parentDefaultMemberId ?? undefined;
}

// 카테고리를 바꿀 때 귀속자 칸에 넣을 값.
// 귀속자 칸이 비어 있거나, 폼 기본값(baseline) 그대로거나, 직전 카테고리의 기본 귀속자로 채워져 있던
// 경우에만 새 카테고리의 기본 귀속자로 바꾼다 — 사용자가 직접 고른 다른 사람은 덮어쓰지 않는다.
// 새 카테고리에 기본값이 없으면, 직전 기본값으로 채워져 있던 칸만 폼 기본값으로 되돌린다.
export function memberForCategory(
  categories: store.Category[],
  prevCategoryId: string,
  nextCategoryId: string,
  currentMemberId: string,
  baseline = ""
): string {
  const prev = defaultMemberOf(categories, prevCategoryId);
  const next = defaultMemberOf(categories, nextCategoryId);
  const filledByPrev = prev !== undefined && currentMemberId === String(prev);
  const auto = currentMemberId === "" || currentMemberId === baseline || filledByPrev;
  if (!auto) return currentMemberId;
  if (next !== undefined) return String(next);
  return filledByPrev ? baseline : currentMemberId;
}

// ── 날짜·숫자 표시 공용 도우미 (화면마다 따로 두던 것을 모았다) ──
export const WEEKDAYS = ["일", "월", "화", "수", "목", "금", "토"];
export const pad2 = (n: number) => String(n).padStart(2, "0");
/** "YYYY-MM" 에 n 개월을 더한다. */
export const addYM = (ym: string, n: number) => {
  const [y, m] = ym.split("-").map(Number);
  const t = y * 12 + (m - 1) + n;
  return `${Math.floor(t / 12)}-${pad2((t % 12) + 1)}`;
};
/** "2026-07" → "7월" */
export const monthLabel = (ym: string) => `${Number(ym.slice(5, 7))}월`;
/** "2026-07-05" → "7/5" (빈 값은 "") */
export const shortDate = (d: string) => (d ? `${Number(d.slice(5, 7))}/${Number(d.slice(8, 10))}` : "");
/** base(기본 오늘)부터 d 까지 남은 날 수. 지났으면 음수. */
export const daysUntil = (d: string, base: string = today()) =>
  Math.round((new Date(`${d}T00:00:00`).getTime() - new Date(`${base}T00:00:00`).getTime()) / 86400000);
/** +1,000원 / −1,000원 / 0원 */
export const signedWon = (n: number) => (n > 0 ? "+" : n < 0 ? "−" : "") + won(Math.abs(n));
/** 선택 칸 값("" = 없음) → id */
export const idOrUndef = (s: string) => (s ? Number(s) : undefined);
/** 입력 칸의 퍼센트("4.5") ↔ bp(450) */
export const pctToBp = (s: string) => Math.round((Number(s) || 0) * 100);
export const bpToInput = (bp: number) => (bp ? String(bp / 100) : "");
