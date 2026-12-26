import { useId } from "react";
import styles from "./FishPortrait.module.css";

export type PortraitMotion = "idle" | "talking" | "happy" | "wave" | "walk";
export type PortraitExpression = "idle" | "happy" | "curious" | "shy";

export interface FishPortraitProps {
  className?: string;
  motion?: PortraitMotion;
  talking?: boolean;
  /** 原创表情：happy / curious / shy。其余本机模型的名称回到自然态。 */
  expression?: string | null;
  /** 不传时偶尔踏两小步，显式 true 连续走、false 站定。 */
  walking?: boolean;
}

/** 头、肩、腰和鞋分开设轴。舞台、水印和设置预览同时存在时不共享 SVG 定义。 */
export function FishPortrait({ className, motion = "idle", talking = false, expression, walking }: FishPortraitProps) {
  const mood = expression === "happy" || expression === "curious" || expression === "shy"
    ? expression : "idle";
  return (
    <svg
      className={[styles.portrait, className].filter(Boolean).join(" ")}
      viewBox="0 -8 480 640"
      xmlns="http://www.w3.org/2000/svg"
      aria-hidden="true"
      focusable="false"
      pointerEvents="none"
      data-expression={mood}
      data-motion={motion}
      data-talking={talking}
      data-walking={walking}
      fill="none"
      stroke="#243763"
      strokeWidth="3.2"
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      <Tide />
      <Legs />
      <g className={styles.stride}>
        <BackHair />
        <Skirt />
        <g className={styles.breathe}>
          <SailorJacket />
          <g className={styles.head}>
            <g transform="rotate(-3 238 210)">
              <Face />
              <Hair />
              <Cap />
            </g>
          </g>
          <WavingArm />
          <g className={styles.cradle}>
            <Whale />
            <HoldingArm />
          </g>
        </g>
      </g>
    </svg>
  );
}

function Tide() {
  const bubble = useId();
  const shadow = useId();
  return (
    <g strokeWidth="1.8">
      <defs>
        <radialGradient id={shadow}>
          <stop stopColor="#315284" stopOpacity=".32" />
          <stop offset="1" stopColor="#4787C5" stopOpacity="0" />
        </radialGradient>
        <g id={bubble}>
          <circle r="13" stroke="#6BC6DA" fill="#B4EEFF" fillOpacity=".28" />
          <path d="M-9-3Q-8-8-2-9" stroke="#FFF" strokeWidth="3.5" />
          <path d="M3 9Q8 8 9 3" stroke="#96E5E9" />
        </g>
      </defs>
      <ellipse cx="242" cy="611" rx="156" ry="17" fill={`url(#${shadow})`} stroke="none" />
      <g className={styles.bubbles}>
        <use href={`#${bubble}`} x="47" y="148" />
        <use href={`#${bubble}`} transform="translate(68 114) scale(.46)" />
        <use href={`#${bubble}`} transform="translate(419 210) scale(.72)" />
        <use href={`#${bubble}`} transform="translate(440 183) scale(.4)" />
        <use href={`#${bubble}`} transform="translate(387 492) scale(.83)" />
        <use href={`#${bubble}`} transform="translate(405 475) scale(.33)" />
      </g>
      <path d="M386 64q2 15 14 17-12 2-14 18-2-16-14-18 12-2 14-17ZM74 450q2 13 12 15-10 2-12 15-2-13-12-15 10-2 12-15Z" fill="#FFE387" stroke="#ECA052" />
      <path d="M415 97v10m-5-5h10M96 447v8m-4-4h8" stroke="#7ADADA" strokeWidth="3" />
    </g>
  );
}

function BackHair() {
  const sea = useId();
  const current = useId();
  return (
    <g className={styles.trail}>
      <defs>
        <linearGradient id={sea} x2="0" y2="1">
          <stop stopColor="#3888CA" />
          <stop offset=".42" stopColor="#233778" />
          <stop offset=".71" stopColor="#393C86" />
          <stop offset=".91" stopColor="#2879B9" />
          <stop offset="1" stopColor="#7DE9EE" />
        </linearGradient>
        <linearGradient id={current} x1=".85" x2=".12" y2="1">
          <stop stopColor="#214989" />
          <stop offset=".53" stopColor="#357AC7" />
          <stop offset=".85" stopColor="#45C2DF" />
          <stop offset="1" stopColor="#B4FCEE" />
        </linearGradient>
      </defs>
      <path d="M86 163C92 77 158 49 247 46c101-2 153 70 147 163-5 73-1 111 36 111 17 0 25-17 17-27 26 17 18 62-17 74 10 21 1 43-23 53 12 5 28 1 35-6-12 35-60 51-96 29-15 14-37 22-61 15l-103-5c-32 19-69 15-91-6-38-2-62-28-62-60 7 13 21 16 35 9-31-16-50-57-27-89 0 26 27 32 39 6 18-37-6-88 10-150Z" fill={`url(#${sea})`} />
      <path d="M102 214c28 60-28 134 1 168 21 25 50-13 53-63l163-6c4 71 40 105 62 71 24-37-27-88 3-152-10 83 75 158 6 199-48 27-86-20-101-42l-112 8c-25 82-146 44-111-32 11-25 36-68 36-151Z" fill="#16285E" stroke="none" opacity=".65" />
      <path d="M372 168c32 44-12 113 36 154 23 20 49 4 44-16 23 58-63 87-89 10-19-56 11-105 9-148Z" fill={`url(#${current})`} />
      <path d="M362 282c-10 43 50 83 57 89 42 38-30 73-58 47 28 4 45-13 26-30-32-28-43-72-25-106Z" fill={`url(#${current})`} />
      <path d="M88 232c-9 49 21 111-34 115-11 1-19-9-20-17-7 33 28 59 53 42-36 38 24 92 73 60-71 20-25-54-29-95Z" fill={`url(#${current})`} />
      <g stroke="#7FDEFB" strokeWidth="2.3">
        <path d="M382 245c-7 65 26 109 57 94m-11-5q9 1 15-6m-62 30c57 40 16 64-7 62M86 368q-26 14-44-8m65 29q-14 29 12 38" />
        <path d="M61 393c-26 0-47-27-40-48m418 18q26-11 25-39M340 431q46 49 91 12" stroke="#4499CC" strokeWidth="1.8" />
      </g>
      <path d="M395 322q20 25 47 12l-9 9 13-4q-24 24-51-17Zm8 70q6 18-17 27l14-2-5 6q24-10 8-31ZM43 350q11 15 37 3l-12 8 8 1q-21 8-33-12Z" fill="#B4FEF3" stroke="none" />
    </g>
  );
}

function Hair() {
  const crown = useId();
  const wave = useId();
  const pearl = useId();
  return (
    <g>
      <defs>
        <radialGradient id={crown} cx=".41" cy=".06" r=".91">
          <stop stopColor="#96EDF2" />
          <stop offset=".28" stopColor="#54C5EE" />
          <stop offset=".59" stopColor="#428AD9" />
          <stop offset=".84" stopColor="#3657B3" />
          <stop offset="1" stopColor="#313D84" />
        </radialGradient>
        <linearGradient id={wave} x1=".26" x2=".65" y2="1">
          <stop stopColor="#4CAAE3" />
          <stop offset=".43" stopColor="#4263C2" />
          <stop offset=".69" stopColor="#348BDB" />
          <stop offset=".9" stopColor="#44D4DE" />
          <stop offset="1" stopColor="#B4FFF5" />
        </linearGradient>
        <radialGradient id={pearl} cx=".28" cy=".22" r=".79">
          <stop stopColor="#FFF" />
          <stop offset=".55" stopColor="#DEFAFF" />
          <stop offset=".88" stopColor="#8CBBED" />
          <stop offset="1" stopColor="#B6FAFA" />
        </radialGradient>
      </defs>
      <path d="M245 58C231 21 263 1 286 13c17 9 3 25-7 17 7-6-14-13-20 6 20-13 41-6 45 10-14-8-32-4-38 13Z" fill="#73DFF7" />
      <path d="M248 47q3-30 25-31" stroke="#FFF" strokeWidth="2.5" />
      <path d="M102 244C43 134 117 31 234 38c69-8 135 34 153 98 9 34 1 69-13 100l-21-20c4-34-11-61-41-86l12 27c-30-5-55-37-62-61 5 30-5 59-32 79q-1-24-14-39-14 23-56 28 26-22 24-46-20 35-59 45l12-20q-27 24-19 72Z" fill={`url(#${crown})`} />
      <path d="M97 166q6-73 97-96-49 18-63 77 18-34 64-52-8 27-22 47 30-23 43-61 30 24 23 77 19-29-1-88 63 16 80 69l-7-20q47 12 63 67-10-106-101-132-130-23-176 112Z" fill="#A8EDFF" opacity=".22" stroke="none" />
      <path d="M135 155q38-28 55-59-3 35-17 55 39-21 50-55-2 39-39 59l-23 9q24-21 23-46-20 35-49 37Zm93-38q10 9 9 41 17-20 23-50 1 42-30 67l-1-22-13-17Zm33-36q24 57 56 66l7 10q-49-7-63-76Zm46 35q47 21 60 62l-13 14q-12-41-47-76Z" fill="#343A96" opacity=".55" stroke="none" />
      <g stroke="#254B9B" strokeWidth="2" opacity=".8">
        <path d="M106 150q9-51 74-75m-34 52q29-40 64-51m-28 63q17-18 20-38m30-32q23 40 9 76m-24-30q-1 8-7 17m63-56q11 35 31 50m-12-61q55 16 77 72m-71-40q37 13 51 42" />
      </g>
      <g stroke="none">
        <path d="M143 94q27-28 82-32l-18 12 22-4-6 9q-23 2-49 15l8-11Zm103-28 13 2 4 11-11-3Zm24 2q50 7 78 42l-26-13 5 10q-19-17-43-20l6-4-16-3Z" fill="#B9FCFF" opacity=".76" />
        <path d="M179 75q15-10 38-10l-9 4-8 1-6 4Zm101 0q11-1 21 6l-15-2Zm23 8 9 3 5 5-11-4Z" fill="#FFF" />
      </g>
      <path d="M211 88q-19 21-23 41m87-40q7 19 18 29m-61-18 3 13m-87 26q14-15 18-24" stroke="#8EDFFE" strokeWidth="2.1" />
      <g className={styles.locks}>
        <path d="M125 133c-42 27-39 78-22 115 17 39 1 66-17 57 13 28 56 9 51-33 12 20 28 26 44 24-44-28-70-94-47-141" fill={`url(#${wave})`} />
        <path d="M357 129c52 42 0 106 36 149 9 10 23 4 22-9 19 24-4 53-36 36-17-9-23-28-21-46q-18 32-47 34c52-31 50-95 30-137" fill={`url(#${wave})`} />
        <path d="M113 164c-22 59 35 114-8 142m14-94q0 35 25 62m220-100q13 31-3 76c-6 30 25 66 43 42" stroke="#2D4CAD" strokeWidth="2.3" />
        <path d="M101 179q-5 37 13 73l-9-9 4 14q-22-42-8-78Zm19 65q20 42-9 58 19-17 9-58Zm254-64q6 26-2 63l-2-15-5 9Zm-6 75q9 42 42 36-22 23-42-36Z" fill="#9CEEF8" stroke="none" />
        <path d="M116 256q13 34-8 46m266-28q10 22 26 22m-42-52q-7 27-27 40" stroke="#D8FFFF" strokeWidth="2.2" />
        <path d="M103 162q-27 46 0 98m277-111q25 42 9 89m-26 19q8 50 50 49" stroke="#32598F" strokeWidth="1.7" />
      </g>
      <g transform="translate(349 132) rotate(19)">
        <path d="M-24 5Q-53-17-35-23l27 9Q3-53 11-29l4 17Q56-19 33 0L20 9q16 38-4 29L0 24q-35 28-28 4Z" fill="#FA9763" />
        <path d="m-33-17 27 7 10-19L10-6l24-2-20 14 7 24L0 15l-23 16 7-25Z" fill="#FFD679" stroke="none" />
        <path d="M-24-12-5-6 3-21m7 19 13-2M-12 7l-3 8" stroke="#FFF3B8" />
        <g fill={`url(#${pearl})`} strokeWidth="2.2">
          <circle r="8" />
          <circle cx="-34" cy="16" r="6" />
          <circle cx="-43" cy="23" r="3.5" />
          <circle cx="30" cy="14" r="4.5" />
        </g>
      </g>
      <path d="m100 151 35-15m-29-5 22 25" stroke="#273568" strokeWidth="9" />
      <path d="m100 151 35-15m-29-5 22 25" stroke="#FFDC88" strokeWidth="5" />
    </g>
  );
}

function Cap() {
  const linen = useId();
  return (
    <g transform="translate(149 73) rotate(-24)" strokeWidth="3">
      <defs>
        <linearGradient id={linen} x1=".23" x2=".82" y2="1">
          <stop stopColor="#FFF" />
          <stop offset=".61" stopColor="#ECFAFF" />
          <stop offset="1" stopColor="#92B8EB" />
        </linearGradient>
      </defs>
      <path d="M-44 10q-44-10-57 24l21-3-2 14q23-4 43-30l-6 30 12-8 9 7 8-38Z" fill="#F6827D" />
      <path d="M-86 27q11-10 25-11m27 6-4 8" stroke="#FFD1A2" />
      <path d="M-49-3C-101-35-70-58-24-53c27-8 79-2 93 12 14 15-4 28-20 39L-2 14Z" fill={`url(#${linen})`} />
      <path d="M-55-36q-13 6 11 18l13-5q-4-16 7-28-7 23 0 26 34-4 57 4l8-12q-2 9 8 15 16-4 21-17-1 15-24 27l-89 3Z" fill="#A8CBF8" stroke="none" />
      <path d="M-63-37q7-8 23-8m15 1q18-9 41-6" stroke="#FFF" strokeWidth="5" />
      <path d="M-51-13Q-1-32 53-10l-4 24Q2-1-48 13Z" fill="#284E8E" />
      <path d="M-48-7Q2-24 50-5M-47 7Q2-9 48 8" stroke="#FFDA80" strokeWidth="2.6" />
      <path d="M-41 11Q4-4 47 12q-3 16-40 10-27-7-48-11Z" fill="#253A72" />
      <path d="M-20 10q36-3 55 5" stroke="#6487B9" strokeWidth="2.5" />
      <circle cy="-11" r="18" fill="#F8B955" />
      <circle cy="-11" r="14" fill="#3171B1" stroke="#FFF3B1" strokeWidth="2" />
      <path d="M0-16v14m-5-10H5m-14 4q9 12 18 0" stroke="#FFF2B7" strokeWidth="2.7" />
      <circle cy="-19" r="2.5" stroke="#FFF2B7" strokeWidth="2.2" />
    </g>
  );
}

function Face() {
  const skin = useId();
  const blush = useId();
  const iris = useId();
  const eye = useId();
  return (
    <g>
      <defs>
        <radialGradient id={skin} cx=".51" cy=".68" r=".55">
          <stop stopColor="#FFF9EF" />
          <stop offset=".74" stopColor="#FFE8DA" />
          <stop offset=".98" stopColor="#FBBBAE" />
        </radialGradient>
        <radialGradient id={blush}>
          <stop stopColor="#FF7D92" stopOpacity=".87" />
          <stop offset="1" stopColor="#FF95A1" stopOpacity="0" />
        </radialGradient>
        <linearGradient id={iris} x2="0" y2="1">
          <stop stopColor="#182044" />
          <stop offset=".43" stopColor="#423D99" />
          <stop offset=".67" stopColor="#227DDB" />
          <stop offset=".88" stopColor="#3FD6E2" />
          <stop offset="1" stopColor="#BFFFF6" />
        </linearGradient>
        <g id={eye}>
          <path d="M142 199c6-34 57-40 69-4q7 38-26 40c-27 2-46-9-43-36Z" fill="#FFFDFD" stroke="none" />
          <path d="M143 207q4-27 66-12c-14-33-63-21-66 12Z" fill="#CAD3ED" stroke="none" />
          <ellipse cx="180" cy="204" rx="25.5" ry="30" fill={`url(#${iris})`} stroke="#253265" strokeWidth="2.7" />
          <ellipse cx="181" cy="199" rx="14" ry="21" fill="#1C2459" stroke="none" />
          <path d="M160 210q9 15 20 13 13-1 20-15-3 22-19 23-17 0-21-21Z" fill="#7EFCF3" stroke="none" />
          <path d="m164 213 3 4m4 3 2 3m7-1v5m7-5 1-2m6-3 2-3" stroke="#D4FFEF" strokeWidth="2.5" />
          <path d="M163 199q-3 5-1 10m37-15q3 5 2 10" stroke="#9BA9FF" strokeWidth="2.4" />
          <path d="M141 212q-2-15-13-21 9 1 13-1l-7-12q6 5 14 4l-1-9 9 5c18-14 49-5 57 23-14-25-61-35-72 11Z" fill="#262342" stroke="#262342" strokeWidth="2.3" />
          <path d="M153 181q20-11 40-1" stroke="#674A78" strokeWidth="2.1" />
          <path d="M145 223q5 8 19 10m-11-4-2 3m46-2 4-2" stroke="#904E6A" strokeWidth="2" />
        </g>
      </defs>
      <path d="M108 189C102 112 149 68 238 68c81 0 136 44 131 120-3 67-58 104-131 104-69 0-125-35-130-103Z" fill={`url(#${skin})`} stroke="#673D53" />
      <path d="M120 208q0-24 19-41l-4 8 40-30-14 26q34-1 54-26l16 40q25-14 34-65 16 38 66 46l-8-18q18 18 30 65l4-89L206 76l-81 43Z" fill="#F09C99" stroke="none" opacity=".48" />
      <g className={styles.flush} fill={`url(#${blush})`} stroke="none">
        <ellipse cx="155" cy="241" rx="40" ry="19" />
        <ellipse cx="321" cy="241" rx="40" ry="19" />
      </g>
      <path d="m143 244 4-6m4 8 4-7m6 7 3-6m148 6 4-6m5 6 3-7m5 5 3-6" stroke="#E68086" strokeWidth="2" />
      <path d="M150 236h5m163 0h5" stroke="#FFF0E6" strokeWidth="3.8" />
      <path className={styles.brows} d="M151 166q19-15 43-3m88 0q25-12 43 3" stroke="#7D495F" strokeWidth="3.3" />
      <g className={styles.eyes}>
        <g className={styles.blink}>
          <use href={`#${eye}`} />
          <use href={`#${eye}`} transform="translate(476 0) scale(-1 1)" />
          <g stroke="none" fill="#FFF">
            {[168, 284].map((x) => (
              <g key={x} transform={`translate(${x} 190)`}>
                <ellipse rx="7.7" ry="8.8" />
                <circle cx="13" cy="-5" r="3" />
                <path d="M25 11q1 7 7 8-6 1-7 8-1-7-7-8 6-1 7-8Z" />
                <circle cx="8" cy="30" r="2.2" />
              </g>
            ))}
          </g>
        </g>
      </g>
      <g className={styles.smilingEyes} stroke="#38294A" strokeWidth="6">
        <path d="M146 214q31-36 61-3m62 0q28-33 61 3" />
        <path d="m143 204 9 4m172 0 9-4" strokeWidth="4" />
      </g>
      <path d="M235 232q3 2 6 0" stroke="#ECA797" strokeWidth="2.6" />
      <path d="M233 266q5 2 10 0" stroke="#F8BCAE" strokeWidth="2.3" />
      <g stroke="#853F56" strokeWidth="2.7">
        <path className={styles.smile} d="M219 248q9 9 19 2 10 7 19-2" />
        <ellipse className={styles.surprise} cx="238" cy="252" rx="6.5" ry="8" fill="#C55570" />
        <g className={styles.voice}>
          <path d="M219 246q18 4 38 0c-1 23-35 23-38 0Z" fill="#973B5C" />
          <path d="M224 255q14-8 28 0-14 14-28 0Z" fill="#FF91A2" stroke="none" />
          <path d="m225 248 7 1-4 5Z" fill="#FFF8EA" stroke="none" />
        </g>
      </g>
    </g>
  );
}

function Legs() {
  const leg = useId();
  const shoe = useId();
  return (
    <g>
      <defs>
        <linearGradient id={shoe} x1=".3" x2=".6" y2="1">
          <stop stopColor="#93EAF3" />
          <stop offset=".48" stopColor="#49B2D6" />
          <stop offset="1" stopColor="#3165A6" />
        </linearGradient>
        <g id={leg}>
          <path d="M172 470h58l-7 105h-46Z" fill="#FFE6D3" />
          <path d="M174 483h53l-3 36q-19 6-48-1Z" fill="#E68990" opacity=".56" stroke="none" />
          <path d="M171 523q25 9 55 1l-5 55h-46Z" fill="#F7FEFF" />
          <path d="M174 528q12 10 27 9l-14 2 6 28h-16Z" fill="#B9D6F1" stroke="none" />
          <path d="M175 534q21 6 47 1m-46 6q22 7 45 1" stroke="#47BBCE" strokeWidth="3.5" />
          <path d="M165 559q33 9 59-1l5 42q-45 15-92 2-4-19 21-25Z" fill={`url(#${shoe})`} />
          <path d="M177 568q15 2 37-2l4 27-32 5Z" fill="#27669D" stroke="none" />
          <path d="M139 598q0-18 22-19 19 5 18 24Z" fill="#F2F9FF" strokeWidth="2.2" />
          <path d="M147 590q3-6 11-6m11-14 17 7m-20 1 15 6" stroke="#FFF" strokeWidth="4.1" />
          <path d="M136 594q32 8 91-2c5-1 7 13 2 16-17 8-77 11-94 3-5-2-6-18 1-17Z" fill="#D7F0F6" />
          <path d="M141 606q17 5 43 2m11-1 25-4" stroke="#7AADC9" strokeWidth="2.2" />
          <path d="m207 568 4 7 8 1-6 6 1 8-7-4-7 4 1-8-6-6 8-1Z" fill="#FFD579" strokeWidth="2" />
          <circle cx="206" cy="577" r="2.8" fill="#FFFBDB" stroke="none" />
        </g>
      </defs>
      <g className={styles.leftLeg}>
        <use href={`#${leg}`} />
      </g>
      <g className={styles.rightLeg}>
        <use href={`#${leg}`} transform="translate(480 0) scale(-1 1)" />
      </g>
    </g>
  );
}

function Skirt() {
  const pleats = useId();
  return (
    <g className={styles.skirt}>
      <defs>
        <linearGradient id={pleats} x2="0" y2="1">
          <stop stopColor="#13275C" />
          <stop offset=".6" stopColor="#33488D" />
          <stop offset="1" stopColor="#486FBC" />
        </linearGradient>
      </defs>
      <path d="M129 484q5 22 38 16 10 17 40 8 11 13 34 3 22 10 37-3 30 8 39-10 29 5 34-13l-31-39H161Z" fill="#D5F0FD" />
      <path d="M160 425h156l43 60q-18 13-47 7-19 14-43 7-26 9-59 0-25 8-45-6-28 7-44-7Z" fill={`url(#${pleats})`} />
      <path d="m149 490 34-48-15 48 28-47-12 53 27-46-4 45 12-43 9 47 12-44 7 46 7-50 15 44 1-46 18 44-10-47 29 44-13-49 34 48-16-48 30 38-28-54H159Z" fill="#182C68" opacity=".76" stroke="none" />
      <path d="M133 478q13 9 33 4 20 13 44 6 31 9 58 0 23 6 42-7 21 5 36-4" stroke="#96F3FB" strokeWidth="3.5" />
      <path d="M133 472q13 9 34 4 20 13 42 6 32 9 58 0 23 6 42-7 21 5 34-4" stroke="#FEFFEE" strokeWidth="1.6" />
    </g>
  );
}

function SailorJacket() {
  const cloth = useId();
  return (
    <g>
      <defs>
        <linearGradient id={cloth} x1=".15" x2=".76" y2="1">
          <stop stopColor="#B7FFF8" />
          <stop offset=".6" stopColor="#5ACED6" />
          <stop offset="1" stopColor="#3484B6" />
        </linearGradient>
      </defs>
      <path d="M169 268c-51-3-68 40-44 62-19 6-41 34-38 56 5 32 41 42 68 22l-11 36q88 34 191 0l-5-25c42 6 68-33 43-75l-24-20c23-33-3-61-40-59Z" fill={`url(#${cloth})`} />
      <path d="M169 280c-28 14-46 22-38 51l-10 7 12 29-13 30q25-4 41-26l-10 33q23 11 31 27l146 10-15-96 37-17-13-47Z" fill="#2879AE" opacity=".52" stroke="none" />
      <path d="M149 434q90 25 181-4l6 23q-94 28-192 2Z" fill="#A3E7EB" />
      <path d="M156 441l-2 11m12-9-2 11m12-8-1 11m10-9-1 12m12-9-1 11m11-10-1 10m11-10v10m10-9v10m11-10v11m11-11v10m11-11v10m10-12 1 10m9-10 1 9m9-11 2 10m8-13 2 11m8-14 3 11m8-14 3 11" stroke="#529DBE" strokeWidth="2" />
      <path d="M155 283q-14 14-12 37l96 48 97-54q0-26-21-37Z" fill="#F6FFFF" />
      <path d="M153 311q43 25 86 44l87-48" stroke="#2D5391" strokeWidth="5.5" />
      <path d="M154 303q44 25 85 43l86-47" stroke="#5ABFD3" strokeWidth="2.5" />
      <path d="M180 277q17 23 59 53 40-27 57-54Z" fill="#28417C" />
      <path d="M190 281q16 18 49 40l40-35" stroke="#B1EFF0" strokeWidth="3" />
      <path d="M237 318c-15-22-48-19-48-11l-1 26c3 12 21 8 36 0l-22 31 25-6 12 11 10-34c18 6 41 5 41-4l-2-26c-1-12-32-5-51 13Z" fill="#F78076" />
      <path d="M197 325q12-10 32-1-17 0-32 10Zm78-15q-10 3-24 15l27 4-22-6Zm-47 24 10 4-17 14Z" fill="#BD4D6A" stroke="none" />
      <path d="M196 313q3-6 13-4m59-2 9-2" stroke="#FFD5AB" />
      <circle cx="239" cy="325" r="14" fill="#F7B449" />
      <circle cx="239" cy="325" r="9" fill="#54D5DA" stroke="#FFF6B5" strokeWidth="2.5" />
      <circle cx="236" cy="322" r="3.2" fill="#FBFFFF" stroke="none" />
    </g>
  );
}

function WavingArm() {
  const sleeve = useId();
  return (
    <g className={styles.wave}>
      <defs>
        <linearGradient id={sleeve} x1=".13" x2=".86" y2=".82">
          <stop stopColor="#DBFFF7" />
          <stop offset=".52" stopColor="#61DCDE" />
          <stop offset="1" stopColor="#3187BA" />
        </linearGradient>
      </defs>
      <g className={styles.hand}>
        <path d="M62 308q-8-9-16-23l-12-19c-4-7 4-12 9-6l9 11-12-26c-3-9 6-12 10-5l11 22-6-27c-2-10 10-12 12-3l7 28 2-21c1-9 12-8 12 2l-1 31q9-19 18-14c7 4-4 15-6 26-1 10-5 19-11 24l6 13-29 7Z" fill="#FFE7D5" stroke="#653F55" strokeWidth="2.8" />
        <path d="M54 280q12 4 20-2-6 12 5 22l-10 9q-10-9-15-29Z" fill="#FFBAAF" opacity=".55" stroke="none" />
        <path d="M82 271q-11 12-5 20m-21-13 8 1m-6-10 4 4m7-3 3 3" stroke="#DF9089" strokeWidth="2.2" />
        <path d="M62 260q-3-11-3-17m-10 17-5-12" stroke="#FFF9DE" strokeWidth="2.7" />
      </g>
      <path d="M53 321q16-12 43-18c26 8 41 31 49 59 10 38-34 66-62 34-16-18-23-48-30-75Z" fill={`url(#${sleeve})`} />
      <path d="M64 337q12 11 41-7l-11 14q30-2 33 15l-21-3q19 9 15 29-20 20-40-6 25 48 58 12 25-37-43-86Z" fill="#277DAD" opacity=".48" stroke="none" />
      <path d="M51 312q22-16 46-19l12 26q-22 2-49 20Z" fill="#E9FFFF" />
      <path d="M56 319q22-14 42-17m-39 24q22-14 42-17" stroke="#407CBB" strokeWidth="3.5" />
      <path d="M72 346q4 24 17 30m-5-16 6 9" stroke="#CAFFEE" strokeWidth="4" />
      <path d="M97 344q14-5 27 3m-8 42 9-11" stroke="#236B9F" strokeWidth="2.5" />
      <circle cx="104" cy="325" r="6" fill="#FFC260" strokeWidth="2.2" />
      <path d="M102 323h2" stroke="#FFF6AE" />
    </g>
  );
}

function Whale() {
  const water = useId();
  const belly = useId();
  return (
    <g>
      <defs>
        <linearGradient id={water} x1=".52" x2=".38" y2="1">
          <stop stopColor="#80E7FF" />
          <stop offset=".43" stopColor="#3F9DE7" />
          <stop offset=".8" stopColor="#325FC1" />
          <stop offset="1" stopColor="#284797" />
        </linearGradient>
        <linearGradient id={belly} x1=".58" x2=".35" y2="1">
          <stop stopColor="#FFFDF1" />
          <stop offset=".71" stopColor="#DBF1FF" />
          <stop offset="1" stopColor="#9EC3E6" />
        </linearGradient>
      </defs>
      <g className={styles.tail}>
        <path d="M172 388q-9-13-8-27-39-1-42-32 27-9 43 11 5-26 36-30 6 31-22 43 6 17 22 23Z" fill={`url(#${water})`} />
        <path d="M131 333q18 2 26 12m17-6q7-16 18-21" stroke="#C0F8FF" strokeWidth="4" />
        <path d="M138 345q18 14 27 7m8-4q12 1 19-12" stroke="#306EBB" strokeWidth="2.6" />
      </g>
      <path d="M171 359c21 23 42 19 67 3 25-17 51-26 79-20 37 8 59 44 43 75-16 32-65 43-115 35-51-7-77-45-82-85" fill={`url(#${water})`} />
      <path d="M168 381q24 42 97 26c40-8 64 13 96-5-5 39-60 58-116 48-42-8-67-36-77-69Z" fill={`url(#${belly})`} stroke="none" />
      <path d="M193 405q18 13 34 11m37-2q2 18-12 31m25-31q3 21-8 32m24-31q3 19-6 29m20-27q3 16-6 25" stroke="#93BDD8" strokeWidth="2.2" />
      <path d="M247 363q31-23 68-13l-15 2 11 4q-24-3-49 7l7-6Zm-49 21q10 4 26-1l-5 6q-11 3-21-5Z" fill="#A1EEFF" stroke="none" />
      <path d="M266 354q13-6 25-6m9 0 5 1m14 4 6 3" stroke="#F2FFFF" strokeWidth="3.8" />
      <ellipse cx="317" cy="385" rx="8.8" ry="11" fill="#192548" strokeWidth="2.2" />
      <circle cx="315" cy="381" r="3.5" stroke="none" fill="#FFF" />
      <path d="M316 391h3" stroke="#48D9E1" strokeWidth="2.5" />
      <ellipse cx="304" cy="400" rx="12" ry="5" fill="#FF9CA7" stroke="none" />
      <path d="M299 399h3m6 0h1" stroke="#FFD6BD" strokeWidth="2" />
      <path d="M337 402q17 9 27-7" strokeWidth="3.2" />
      <path d="M262 396c-21-3-37 13-47 33q33 6 51-21" fill={`url(#${water})`} />
      <path d="M223 422q9-14 24-18" stroke="#87DBFF" strokeWidth="3.5" />
      <path d="M236 381q9-7 16-3m5-6 5-1m-13 16 3-1" stroke="#C0F9FF" strokeWidth="5" />
      <path d="M275 378q2 7 8 8-6 1-8 8-1-7-8-8 7-1 8-8Z" fill="#FFE790" stroke="none" />
    </g>
  );
}

function HoldingArm() {
  return (
    <g>
      <path d="M325 424q-13-12-22-7-5 3 2 10l-20 2c-16 4-15 23-2 27q23 8 48-3Z" fill="#FFE3D0" stroke="#68445B" />
      <path d="M285 455q20-1 25-10l-6-9 15 4 3 12q-17 9-37 3Z" fill="#F4AC9E" stroke="none" />
      <path d="m276 440 15-2m-13 10 14-2m13-18 5 1" stroke="#D58E89" strokeWidth="2.2" />
      <path d="M377 359c28 54 5 105-58 105l-10-42q63-2 60-51" fill="#5ECED7" />
      <path d="M375 387q10 47-52 53l3 20q59-3 57-68Z" fill="#3183AD" stroke="none" />
      <path d="M367 399q-6 16-26 23m1 8 13-5" stroke="#B1FAED" strokeWidth="4" />
      <path d="M333 423q19-2 34-15" stroke="#2876A4" strokeWidth="2.3" />
      <path d="M304 421q10-5 26-4l11 44q-9 8-28 7Z" fill="#E8FBFF" />
      <path d="M313 423l9 40m-1-40 9 38" stroke="#407CBB" strokeWidth="3.5" />
      <circle cx="339" cy="431" r="6" fill="#FFCA66" strokeWidth="2.2" />
      <path d="M337 429h2" stroke="#FFF6AE" />
    </g>
  );
}
