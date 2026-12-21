pub fn sum(a: i32, b: i32) -> i32 {
    a + b
}

#[cfg(test)]
mod tests {
    use super::sum;

    #[test]
    fn passes() {
        assert_eq!(sum(3, 4), 7);
    }

    #[test]
    fn regression() {
        let got = sum(3, 4);
        assert_eq!(got, 8, "Expected 8, got {got}");
    }
}
