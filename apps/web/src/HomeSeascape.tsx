import styles from "./Home.module.css";

/** 近岸的层叠水纹与海草。独立于人物图片，换图时不需要重画背景。 */
export function HomeSeascape() {
  return (
    <svg
      className={styles.sea}
      viewBox="0 0 1440 260"
      preserveAspectRatio="none"
      aria-hidden="true"
      focusable="false"
    >
      <path
        fill="var(--chat-home-water)"
        opacity=".44"
        d="M0 63C207 2 383 66 547 106S861 166 1066 89 1324 53 1440 23V260H0Z"
      />
      <path
        fill="var(--chat-home-depth)"
        opacity=".16"
        d="M0 81Q151 155 371 136T778 148Q995 192 1230 105T1440 87V260H0Z"
      />
      <path
        fill="none"
        stroke="var(--chat-home-sheen)"
        strokeWidth="2"
        d="M-10 79C157 153 273 140 442 126S820 122 964 157 1278 166 1460 74"
      />
      <path
        fill="var(--chat-home-depth)"
        opacity=".23"
        d="M0 134Q194 229 429 191C679 147 770 235 1008 199Q1311 127 1440 151V260H0Z"
      />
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
