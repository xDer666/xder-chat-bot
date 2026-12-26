import type { ReactNode } from "react";
import type { Item } from "./room";

/** 同一件小家具在房间与收纳栏共用轮廓。底部的接触面在 y=94。 */
const drawings = {
  chair: (
    <>
      <path fill="var(--wood)" d="M21 72v21h8l4-21m32 0 4 21h8V72" />
      <path fill="var(--coral)" d="M17 66Q-6 29 18 24 23 7 38 13 50 1 62 13 77 7 82 24q24 5 1 42Z" />
      <path d="M19 25 35 56m3-42 6 41m18-41-6 41m25-30L65 56" opacity=".52" />
      <rect x="15" y="55" width="70" height="29" rx="12" fill="var(--coral)" />
      <rect x="18" y="52" width="64" height="20" rx="10" fill="var(--cream)" />
      <path fill="var(--blush)" d="M26 59a10 10 0 1 0-17 5l4 14h13Zm48 0a10 10 0 1 1 17 5l-4 14H74Z" />
    </>
  ),
  lamp: (
    <>
      <ellipse cx="50" cy="45" rx="46" ry="44" fill="var(--sun)" opacity=".28" stroke="none" />
      <ellipse cx="50" cy="88" rx="23" ry="6" fill="var(--teal)" />
      <path strokeWidth="6" d="M50 40v45" />
      <path stroke="var(--sun)" strokeWidth="2" d="M50 40v45" />
      <path fill="var(--cream)" d="M40 40a10 10 0 0 0 20 0" />
      <path d="M24 39q8 6 2 13t2 12m46-25q-8 6-2 13t-2 12M37 41v14m26-14v14" />
      <path fill="var(--sun)" d="M12 36C18-7 82-7 88 36q-9 11-19 0-9 11-19 0-9 11-19 0-9 11-19 0Z" />
      <path stroke="var(--cream)" strokeWidth="5" d="M27 23q5-9 15-10" />
    </>
  ),
  plant: (
    <>
      <path strokeWidth="4" d="M50 68q-2-22-24-37m22 39q4-29 26-42M49 60V22" />
      <path fill="var(--leaf)" d="M44 47C20 58 11 44 7 25q27-5 37 22Zm6-8Q27 25 43 4q27 7 7 35Z" />
      <path fill="var(--teal)" d="M58 48q-6-28 27-32 8 25-27 32Z" />
      <path fill="var(--cream)" d="m23 61 7 26q2 10 38 5l9-31Z" />
      <rect x="18" y="55" width="64" height="11" rx="5" fill="var(--coral)" />
      <path stroke="var(--coral)" strokeWidth="4" d="m33 76 9 6 8-6 8 6 8-6" />
    </>
  ),
  tea: (
    <>
      <path fill="var(--wood)" d="M21 56 17 90h8l9-34m32 0 9 34h8l-4-34M46 54v28h8V54" />
      <rect x="6" y="39" width="88" height="27" rx="13" fill="var(--wood)" />
      <ellipse cx="50" cy="45" rx="44" ry="13" fill="var(--cream)" />
      <path fill="var(--teal)" d="M21 28h24q0 19-12 19T21 28Z" />
      <path d="M45 30q15 2-2 11m-13-20q-8-6 1-13m7 13q-7-5 0-10" />
      <path fill="var(--sun)" d="M59 45v-9q14-13 21-2v11Z" />
      <circle cx="70" cy="30" r="5" fill="var(--coral)" />
    </>
  ),
  radio: (
    <>
      <path d="m32 32 50-25M30 36V24h36v12" strokeWidth="5" />
      <rect x="6" y="32" width="88" height="58" rx="12" fill="var(--sun)" />
      <circle cx="35" cy="61" r="20" fill="var(--cream)" />
      <path d="M24 54h22M21 61h28M24 68h22" />
      <rect x="61" y="46" width="24" height="12" rx="3" fill="var(--teal)" />
      <circle cx="67" cy="72" r="6" fill="var(--coral)" />
      <circle cx="82" cy="72" r="4" fill="var(--cream)" />
    </>
  ),
  tank: (
    <>
      <rect x="9" y="20" width="82" height="68" rx="8" fill="var(--cream)" />
      <path fill="var(--lagoon)" d="M9 34q15-6 41 0t41 0v46H9Z" />
      <rect x="5" y="13" width="90" height="12" rx="5" fill="var(--teal)" />
      <rect x="5" y="80" width="90" height="12" rx="5" fill="var(--teal)" />
      <path fill="var(--coral)" d="M37 54q18-19 35 0-18 20-35 0L24 65V44Z" />
      <circle cx="60" cy="53" r="2" />
      <path d="M73 46h.1M79 40h.1" stroke="var(--cream)" strokeWidth="5" />
      <path d="M25 79q-11-2-9-14m10 14q-2-9 7-10m42 10q8-6 6-19" stroke="var(--leaf)" strokeWidth="6" />
    </>
  ),
  books: (
    <>
      <rect x="10" y="8" width="80" height="85" rx="6" fill="var(--wood)" />
      <path fill="var(--cream)" d="M18 16h64v30H18Zm0 38h64v30H18Z" />
      <path fill="var(--coral)" d="M20 20h13v26H20Zm26 38h13v26H46Z" />
      <path fill="var(--teal)" d="M33 16h12v30H33Zm29 42 10-3 9 26-10 3Z" />
      <path fill="var(--sun)" d="m45 23 10-4 11 23-10 4ZM20 73h26v11H20Z" />
      <path d="M24 64h20v9H24Z" fill="var(--lagoon)" />
    </>
  ),
  whale: (
    <>
      <path fill="var(--lagoon)" d="M72 55Q87 54 79 33q12 2 12 13l6-2q-1 22-24 26" />
      <path fill="var(--teal)" d="M5 65Q4 27 40 27q33 0 41 34 6 31-37 31Q5 92 5 65Z" />
      <path fill="var(--cream)" d="M6 71q28 11 73-1-2 22-36 22Q13 92 6 71Z" />
      <path d="M20 55v3m29-3v3" strokeWidth="5" />
      <path d="M29 60q5 7 10 0M35 20q-1-10-11-9m18 9q3-9 10-7" />
      <path fill="var(--lagoon)" d="M56 69q22-2 15 12-6 6-15-12Z" />
    </>
  ),
} satisfies Record<Item, ReactNode>;

export function Furniture({ item }: { item: Item }) {
  return (
    <svg viewBox="0 0 100 100" aria-hidden="true" focusable="false" fill="none"
      stroke="var(--outline)" strokeWidth="3" strokeLinecap="round" strokeLinejoin="round">
      {drawings[item]}
    </svg>
  );
}
