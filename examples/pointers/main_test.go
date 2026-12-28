package main

func Example() {
	main()

	// Output:
	// the program is read
	//   +1 a -> cat
	//   +1 b -> cat
	//   +1 p -> box
	//   +1 q -> box
	// q = p is removed
	//   -1 b -> cat
	//   -1 q -> box
}
