import styles from "./Home.module.css";

/** 近岸的层叠水纹与海草。独立于人物图片，换图时不需要重画背景。 */
export function HomeSeascape() {
  return (
    <svg
      className={styles.sea}
      viewBox="0 0 1440 900"
      preserveAspectRatio="none"
      aria-hidden="true"
      focusable="false"
    >
      <path fill="var(--home-sky)" d="M0 0h1440v900H0z" />
      <path
        fill="var(--home-water)"
        opacity=".28"
        d="M0 448c184-98 377-65 536 4 163 70 328 89 492 16 174-78 277-94 412-18v450H0Z"
      />
      <path
        fill="var(--home-deep)"
        opacity=".83"
        d="M0 628c155-47 316-28 472 30 178 67 335 79 505 4 169-75 321-69 463-11v249H0Z"
      />
      <path
        fill="none"
        stroke="var(--home-sheen)"
        strokeWidth="3"
        opacity=".72"
        d="M-10 587c190-62 337-32 516 35 150 56 316 73 479 10 175-67 291-77 465-15"
      />
      <path
        fill="var(--home-foam)"
        opacity=".48"
        d="M0 741c126-53 267-37 385 13 156 66 300 68 451 20 192-60 364-47 604 28v98H0Z"
      />
      <path fill="var(--home-reef)" opacity=".72" d="M0 839c88-39 166-28 240 2 48 20 109 20 168-2 64-24 122-17 174 9 71 36 137 32 205-3 66-34 128-28 189 4 77 40 151 35 227-3 80-40 165-35 237 5v49H0Z" />
    </svg>
  );
}

/** 一小群顺着水流游向人物的鱼。 */
export function Shoal() {
  return (
    <svg viewBox="0 0 124 90" className={styles.shoal} aria-hidden="true" focusable="false">
      <g fill="currentColor">
        <path d="M6 51Q21 33 42 46L56 36 52 48 59 57 43 54Q26 69 6 51Z" />
        <path opacity=".7" d="M46 20Q55 9 72 14L80 8 79 16 84 22 73 20Q63 31 46 20Z" />
        <path opacity=".5" d="M80 70Q90 61 101 68L111 62 108 70 112 78 102 74Q90 82 80 70Z" />
      </g>
    </svg>
  );
}
