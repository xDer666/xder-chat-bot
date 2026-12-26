import { useId } from "react";
import styles from "./FishRoom.module.css";

/** 和交互层共用 600 × 390 的画幅，前后排之间留足一个家具的高度。 */
export function Cabin() {
  const windowId = useId();
  return (
    <svg viewBox="0 0 600 390" className={styles.cabin} aria-hidden="true" focusable="false"
      fill="none" strokeLinecap="round" strokeLinejoin="round">
      <defs>
        <clipPath id={windowId}>
          <rect x="153" y="17" width="294" height="143" rx="36" />
        </clipPath>
      </defs>
      <path fill="var(--wall)" d="M0 0h600v390H0z" />
      <path stroke="var(--trim)" strokeWidth="5" opacity=".5"
        d="M21 0v210M54 0v210M87 0v210m33-210v210M480 0v210M513 0v210M546 0v210M579 0v210" />
      <path fill="var(--trim)" d="M0 161h600v57H0z" />
      <path stroke="var(--beam)" strokeWidth="5" opacity=".45" d="M0 161h600M0 202h600" />
      <g clipPath={`url(#${windowId})`}>
        <path fill="var(--sky)" d="M150 12h300v150H150z" />
        <circle cx="372" cy="57" r="26" fill="var(--sun)" />
        <circle cx="361" cy="49" r="22" fill="var(--sky)" className={styles.moon} />
        <path fill="var(--cream)" opacity=".92" d="M167 74q2-12 24-12 7-23 27-17 9 2 12 14 22-1 26 15Z" />
        <path stroke="var(--trim)" strokeWidth="3" d="M272 42q8-4 14 4 4-9 13-8m13 22q5-2 9 3 2-6 9-6" />
        <path fill="var(--coast)" d="M141 111q40-47 73-16l31 16q58-30 98 0l41-17q56-28 74 5v51H141Z" />
        <path fill="var(--sea)" d="M144 106h310v62H144z" />
        <path fill="var(--glint)" d="M151 136q34-14 77-4 75 17 126-3t100 8v29H151Z" />
        <path stroke="var(--cream)" strokeWidth="3" opacity=".85"
          d="M179 122h18m13 0h5m158-4h33m-25 7h10m-167 11h38m-50 9h16m172-1h16" />
        <path fill="var(--coral)" d="M225 109h46l-8 9h-31Z" />
        <path fill="var(--cream)" d="M249 77v29h-21Zm4 6 14 23h-14Z" />
      </g>
      <rect x="151" y="15" width="298" height="147" rx="37" stroke="var(--beam)" strokeWidth="11" />
      <path stroke="var(--trim)" strokeWidth="7" d="M200 20v136M400 20v136M149 89h301" />
      <rect x="132" y="155" width="336" height="14" rx="7" fill="var(--beam)" />
      <path stroke="var(--trim)" strokeWidth="4" d="M139 158h318" />
      <g stroke="var(--outline)" strokeWidth="4">
        <path d="M78 0v23" />
        <circle cx="78" cy="65" r="42" fill="var(--coral)" />
        <circle cx="78" cy="65" r="33" fill="var(--cream)" />
        <path d="M78 41v4m0 40v4M54 65h4m40 0h4M64 57l14 8 9-15" />
        <circle cx="78" cy="65" r="3" fill="var(--sun)" />
        <path d="M480 45q41-32 80 0" />
        <rect x="475" y="42" width="94" height="73" rx="7" fill="var(--cream)" />
        <path fill="var(--lagoon)" stroke="none" d="M484 51h76v55h-76z" />
        <path fill="var(--sun)" d="m522 56 7 15 16 1-12 12 3 15-14-8-14 8 3-15-12-12 16-1Z" />
      </g>
      <path fill="var(--floor)" d="M0 207h600v183H0z" />
      <path stroke="var(--grain)" strokeWidth="3" opacity=".55"
        d="M0 247h600M0 308h600M0 382h600M39 207 0 247m128-40-76 101m144-101-90 183m161-183-28 183m322-183 39 40m-128-40 76 101m-144-101 90 183M333 207l28 183" />
      <path fill="var(--light)" opacity=".25" d="M160 207h277l-99 183H0v-19Z" />
      <ellipse cx="300" cy="297" rx="168" ry="71" fill="var(--rug)" />
      <ellipse cx="300" cy="297" rx="153" ry="61" stroke="var(--trim)" strokeWidth="4" strokeDasharray="12 7" />
      <path fill="var(--trim)" d="M300 349q-2-18-27-20 4 18 27 20 23-2 27-20-25 2-27 20Z" />
      <ellipse cx="300" cy="305" rx="57" ry="13" fill="var(--outline)" opacity=".22" />
    </svg>
  );
}
